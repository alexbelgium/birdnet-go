package classifier

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tphakala/birdnet-go/internal/inference/bsgbat"
)

func TestBSGBatBelgiumCatalogEntry(t *testing.T) {
	t.Parallel()

	const (
		catalogID    = "bsg-bat-belgium"
		repo         = "alexbelgium/BSG-BAT-Belgium"
		modelFile    = "BSG-BAT-Belgium-E2full_fp32.onnx"
		modelSize    = 83097638
		modelSHA256  = "dee82af51e0b69508e75b318013fee0329505a277ec1cb0d394e80f08cde30c0"
		labelsFile   = "BSG-BAT-Belgium-E2full_fp32_Labels.txt"
		labelsSize   = 676
		labelsSHA256 = "d90684af4edbea28eab799418f82e3f7b9f162642c19c0271e977b6f31216a37"
		licenseURL   = "https://creativecommons.org/licenses/by-nc-sa/4.0/legalcode"
		species      = 17
	)
	entry, ok := GetCatalogEntry(catalogID)
	require.True(t, ok)
	assert.Equal(t, "BSG-BAT Belgium", entry.Name)
	assert.Equal(t, "Belgium", entry.Region)
	assert.Equal(t, "alexbelgium", entry.Author)
	assert.Equal(t, "CC-BY-NC-SA-4.0", entry.License)
	assert.False(t, entry.CommercialUse)
	assert.True(t, entry.RequiresONNX)
	assert.Equal(t, CategoryBat, entry.Category)
	assert.Equal(t, ChannelExperimental, entry.Channel)
	assert.Equal(t, RegistryIDBSGBat, entry.RegistryID, "runs on the BSG-BAT front end and loader")
	assert.Equal(t, species, entry.SpeciesCount)
	assert.Equal(t, repo, entry.HuggingFaceRepo)
	assert.Equal(t, "https://huggingface.co/"+repo, entry.UpstreamURL)
	assert.Contains(t, entry.Description, "zenodo.15495676", "credits the upstream BSG-BAT model")
	assert.Empty(t, entry.Variants)
	assert.Equal(t, []RepoDocument{{Repo: repo, Kind: "license", URL: licenseURL}}, EntryDocuments(&entry))
	assert.ElementsMatch(t, []CatalogFile{
		{RemotePath: modelFile, LocalName: modelFile, Role: RoleModel, SHA256: modelSHA256, SizeBytes: modelSize},
		{RemotePath: labelsFile, LocalName: labelsFile, Role: RoleLabels, SHA256: labelsSHA256, SizeBytes: labelsSize},
	}, entry.Files)

	// The vendored label file is the published one and parses on the BSG-BAT path:
	// 17 species, then exactly one Background class as the last output.
	labelsData, err := os.ReadFile(filepath.Join("testdata", labelsFile))
	require.NoError(t, err)
	assert.Len(t, labelsData, labelsSize)
	assert.Equal(t, labelsSHA256, fmt.Sprintf("%x", sha256.Sum256(labelsData)))
	labels, backgroundIndex, err := parseBSGBatLabels(labelsData)
	require.NoError(t, err)
	require.Len(t, labels, species)
	assert.Equal(t, species, backgroundIndex, "Background is the last output")
	for _, label := range labels {
		assert.NotEqual(t, bsgbat.BackgroundLabel, label)
		assert.NotContains(t, label, "/", "a slash would become a directory in clip paths: %q", label)
		assert.False(t, strings.HasPrefix(strings.ToLower(label), "noise"), "unexpected noise label %q", label)
	}
}
