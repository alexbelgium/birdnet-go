package classifier

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tphakala/birdnet-go/internal/conf"
	"github.com/tphakala/birdnet-go/internal/conf/conftest"
	"github.com/tphakala/birdnet-go/internal/errors"
	"github.com/tphakala/birdnet-go/internal/logger"
)

// batFamilyManager returns a manager with BattyBirdNET Bavaria and Belgium installed
// and old serving their shared registry ID. The bat model is enabled when enabled is set.
func batFamilyManager(t *testing.T, old ModelInstance, enabled bool) (*Orchestrator, *ModelManager) {
	t.Helper()
	settings := conftest.GetTestSettings()
	settings.Models.Enabled = []string{conf.ModelIDBirdNET}
	if enabled {
		settings.Models.Enabled = append(settings.Models.Enabled, conf.ModelIDBat)
	}
	conftest.SetTestSettings(settings)
	t.Cleanup(func() { conftest.SetTestSettings(nil) })

	o := newTestOrchestrator(t, &mockModelInstance{id: RegistryIDBirdNETV24})
	o.models[RegistryIDBat] = &modelEntry{instance: old}
	mm := NewModelManager(t.TempDir(), o, nil)
	for _, id := range []string{"battybirdnet-bavaria", "battybirdnet-belgium"} {
		mm.installed[id] = InstalledModel{CatalogID: id}
	}
	return o, mm
}

func TestInstallIntoLoadedFamilyActivatesTheNewModel(t *testing.T) {
	// Not parallel: replaces a global builder and global settings.
	entry, ok := GetCatalogEntry("battybirdnet-belgium")
	require.True(t, ok)
	original := openvinoCapableSecondaryBuilders[RegistryIDBat]
	t.Cleanup(func() { openvinoCapableSecondaryBuilders[RegistryIDBat] = original })

	for _, tc := range []struct {
		name     string
		buildErr error
	}{
		{"the new model replaces the loaded one", nil},
		{"a failed build keeps the loaded model", errors.NewStd("build failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old, fresh := &reloadFakeModel{id: RegistryIDBat}, &reloadFakeModel{id: RegistryIDBat}
			o, mm := batFamilyManager(t, old, true)
			openvinoCapableSecondaryBuilders[RegistryIDBat] = func(*Orchestrator, *conf.Settings, int) (ModelInstance, error) {
				if tc.buildErr != nil {
					return nil, tc.buildErr
				}
				return fresh, nil
			}

			err := mm.hotLoadAfterInstall(logger.NewConsoleLogger("test", logger.LogLevelError), &entry, "")

			if tc.buildErr != nil {
				require.ErrorIs(t, err, tc.buildErr)
				assert.Same(t, ModelInstance(old), o.models[RegistryIDBat].instance)
				assert.Zero(t, old.closes.Load())
				return
			}
			require.NoError(t, err)
			assert.Same(t, ModelInstance(fresh), o.models[RegistryIDBat].instance)
			assert.EqualValues(t, 1, old.closes.Load())
		})
	}
}

func TestUninstallLoadsTheRemainingModelOfTheFamily(t *testing.T) {
	// Not parallel: replaces a global loader and global settings.
	original := modelLoaders[RegistryIDBat]
	t.Cleanup(func() { modelLoaders[RegistryIDBat] = original })

	for _, tc := range []struct {
		name    string
		enabled bool
	}{
		{"enabled", true},
		{"disabled", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old, survivor := &reloadFakeModel{id: RegistryIDBat}, &reloadFakeModel{id: RegistryIDBat}
			o, mm := batFamilyManager(t, old, tc.enabled)
			modelLoaders[RegistryIDBat] = func(orc *Orchestrator, _ int) error {
				orc.models[RegistryIDBat] = &modelEntry{instance: survivor}
				return nil
			}

			require.NoError(t, mm.Uninstall("battybirdnet-belgium"))
			assert.EqualValues(t, 1, old.closes.Load())
			assert.Equal(t, tc.enabled, o.IsModelLoaded(RegistryIDBat))

			// The last model of the family leaves nothing to load.
			require.NoError(t, mm.Uninstall("battybirdnet-bavaria"))
			assert.False(t, o.IsModelLoaded(RegistryIDBat))
		})
	}
}
