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
		modelFile    = "BSG-BAT-Belgium-v2_fp32.onnx"
		modelSize    = 83097638
		modelSHA256  = "d876d4880e7997b37c6ee6ab7ec0272065a86f1f582003ffcb63a30c9c999a66"
		labelsFile   = "BSG-BAT-Belgium-E2full_fp32_Labels.txt" // shared by every version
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
	assert.Contains(t, entry.Description, "0.87")
	assert.Contains(t, entry.Description, "0.83")
	assert.NotContains(t, entry.Description, "0.57", "v1's own threshold must not be suggested for v2")
	require.Len(t, entry.Variants, 2)
	assert.Equal(t, "fp32-v2", entry.Variants[0].ID)
	assert.True(t, entry.Variants[0].Default)
	assert.Equal(t, "2.0", entry.Version)
	assert.Equal(t, []RepoDocument{{Repo: repo, Kind: "license", URL: licenseURL}}, EntryDocuments(&entry))
	assert.ElementsMatch(t, []CatalogFile{
		{RemotePath: modelFile, LocalName: modelFile, Role: RoleModel, SHA256: modelSHA256, SizeBytes: modelSize},
		{RemotePath: labelsFile, LocalName: labelsFile, Role: RoleLabels, SHA256: labelsSHA256, SizeBytes: labelsSize},
	}, entry.Variants[0].Files)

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

// TestBSGBatBelgiumV1InstallIsOfferedV2 checks that an install of version 1 (the
// E2-full files) is recognised and offered version 2.
func TestBSGBatBelgiumV1InstallIsOfferedV2(t *testing.T) {
	t.Parallel()

	const (
		v1ModelFile  = "BSG-BAT-Belgium-E2full_fp32.onnx"
		v1LabelsFile = "BSG-BAT-Belgium-E2full_fp32_Labels.txt"
	)
	entry, ok := GetCatalogEntry("bsg-bat-belgium")
	require.True(t, ok)

	subdir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(subdir, v1ModelFile), []byte("v1"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(subdir, v1LabelsFile), []byte("labels"), 0o600))

	im, ok := scanVariantEntry(&entry, subdir, v1ModelFile)
	require.True(t, ok, "the version 1 file is recognised as an install")
	assert.Equal(t, "fp32", im.VariantID)
	assert.Equal(t, "1.0", im.Version, "the scanned install reports version 1")
	assert.Equal(t, "1.0", VariantVersion(&entry, im.VariantID))

	next, ok := VariantUpdate(&entry, im.VariantID)
	require.True(t, ok, "version 1 is offered an update")
	assert.Equal(t, "fp32-v2", next.ID)
	assert.Equal(t, "2.0", VariantVersion(&entry, next.ID))

	_, ok = VariantUpdate(&entry, "fp32-v2")
	assert.False(t, ok, "version 2 has no update")

	// A variant swap rewrites only the model path, so both versions must keep the
	// same labels file or the configured label path would go stale.
	labelsOf := func(v *CatalogVariant) CatalogFile {
		for _, f := range v.Files {
			if f.Role == RoleLabels {
				return f
			}
		}
		t.Fatalf("variant %s has no labels file", v.ID)
		return CatalogFile{}
	}
	assert.Equal(t, labelsOf(&entry.Variants[1]), labelsOf(next))
	assert.Equal(t, v1LabelsFile, labelsOf(next).LocalName)
}
