package classifier

import "github.com/tphakala/birdnet-go/internal/logger"

// Several catalog entries can share one registry ID and its settings (the regional
// BattyBirdNET models, or BSG-BAT and its fine-tunes), while the orchestrator holds
// one instance per registry ID. The helpers below keep that instance in step with
// the settings when one entry of a family is installed or removed.

// loadOrReloadFamily activates the model files the settings now name for registryID.
// LoadModel does nothing when the family is already loaded, so installing another
// entry of a loaded family rebuilds the instance instead. A failed rebuild leaves the
// previous instance serving. A family without a reload builder keeps its instance
// until a restart.
func (mm *ModelManager) loadOrReloadFamily(registryID string) error {
	if mm.orchestrator.IsModelLoaded(registryID) {
		if _, ok := mm.orchestrator.variantSwapBuilder(registryID); ok {
			return mm.orchestrator.ReloadForVariantSwap(registryID)
		}
	}
	return mm.orchestrator.LoadModel(registryID)
}

// loadFamilySurvivor loads the installed entry that took over the settings of the
// uninstalled entry's family, if there is one: Uninstall unloaded the family's only
// instance. The caller must not hold mm.mu. A failure is only logged, because the
// uninstall itself succeeded and a restart retries the load.
func (mm *ModelManager) loadFamilySurvivor(removed *CatalogEntry) {
	mm.mu.RLock()
	survivor, _, found := mm.replacementInstall(removed)
	mm.mu.RUnlock()
	if !found || mm.orchestrator == nil || !mm.orchestrator.modelIDEnabled(removed.RegistryID) {
		return
	}
	if err := mm.orchestrator.LoadModel(removed.RegistryID); err != nil {
		GetLogger().Warn("Failed to load the remaining model of the family after an uninstall",
			logger.String("catalog_id", survivor.CatalogID),
			logger.String("registry_id", removed.RegistryID),
			logger.Error(err))
	}
}
