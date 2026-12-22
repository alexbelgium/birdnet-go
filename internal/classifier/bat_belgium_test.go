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

	"github.com/tphakala/birdnet-go/internal/inference/onnx"
)

const (
	belgiumTestLabelsFile = "BattyBirdNET-Belgium-256kHz_Labels.txt"
	belgiumTestSpecies    = 17
)

func TestBatBelgiumCatalogEntry(t *testing.T) {
	t.Parallel()

	const (
		catalogID    = "battybirdnet-belgium"
		repo         = "alexbelgium/BattyBirdNET-Belgium"
		modelFile    = "BattyBirdNET-Belgium-256kHz_b9_fp32.onnx"
		modelSize    = 6487433
		modelSHA256  = "e52c605953911699e5b55c0091926f723683df5733cf5624af63da6b008ff35b"
		labelsSize   = 665
		labelsSHA256 = "3cc2fe3d692c1aa63b9e5ce67ce873486ac481f1b1ebf0cd0b18f91cb3f3257f"
		licenseURL   = "https://creativecommons.org/licenses/by-nc-sa/4.0/legalcode"
	)
	entry, ok := GetCatalogEntry(catalogID)
	require.True(t, ok)
	assert.Equal(t, "BattyBirdNET Belgium", entry.Name)
	assert.Equal(t, "Belgium", entry.Region)
	assert.Equal(t, "alexbelgium", entry.Author)
	assert.Equal(t, "CC-BY-NC-SA-4.0", entry.License)
	assert.False(t, entry.CommercialUse)
	assert.True(t, entry.RequiresONNX)
	assert.Equal(t, CategoryBat, entry.Category)
	assert.Equal(t, RegistryIDBat, entry.RegistryID)
	assert.Equal(t, belgiumTestSpecies, entry.SpeciesCount)
	assert.Equal(t, repo, entry.HuggingFaceRepo)
	assert.Equal(t, "https://huggingface.co/"+repo, entry.UpstreamURL)
	assert.Contains(t, entry.Description, "default bat detection threshold (0.5)")
	assert.NotContains(t, entry.Description, "0.7")
	require.Len(t, entry.Variants, 3)
	assert.Equal(t, "fp32-b9", entry.Variants[0].ID)
	assert.True(t, entry.Variants[0].Default)
	assert.Equal(t, "3.0", entry.Version)
	assert.Equal(t, []RepoDocument{{Repo: repo, Kind: "license", URL: licenseURL}}, EntryDocuments(&entry))

	labelsPath := filepath.Join("testdata", belgiumTestLabelsFile)
	labelsData, err := os.ReadFile(labelsPath)
	require.NoError(t, err)
	assert.Len(t, labelsData, labelsSize)
	assert.Equal(t, labelsSHA256, fmt.Sprintf("%x", sha256.Sum256(labelsData)))

	labels, err := onnx.LoadLabels(labelsPath)
	require.NoError(t, err)
	require.Len(t, labels, belgiumTestSpecies, "one output per bat species, no noise output")
	for _, label := range labels {
		assert.False(t, strings.HasPrefix(strings.ToLower(label), "noise"), "unexpected noise label %q", label)
	}
	assert.ElementsMatch(t, []CatalogFile{
		{RemotePath: modelFile, LocalName: modelFile, Role: RoleModel, SHA256: modelSHA256, SizeBytes: modelSize},
		{RemotePath: belgiumTestLabelsFile, LocalName: belgiumTestLabelsFile, Role: RoleLabels, SHA256: labelsSHA256, SizeBytes: labelsSize},
		{
			RemotePath:      "birdnet-v2.4-embeddings-fp32-dfttrunc.onnx",
			LocalName:       "birdnet-v24-embeddings.onnx",
			Role:            RoleEmbeddings,
			SHA256:          embeddingsSHA256,
			SizeBytes:       embeddingsSizeBytes,
			HuggingFaceRepo: "tphakala/BattyBirdNET-onnx",
		},
	}, entry.Files)
}

// TestBatBelgiumOlderInstallsAreOfferedBuild9 checks that installs of build 6
// (the unversioned model file) and build 8 are recognised and offered build 9.
func TestBatBelgiumOlderInstallsAreOfferedBuild9(t *testing.T) {
	t.Parallel()

	entry, ok := GetCatalogEntry("battybirdnet-belgium")
	require.True(t, ok)

	for _, tc := range []struct {
		modelFile, variantID, version string
	}{
		{"BattyBirdNET-Belgium-256kHz_fp32.onnx", "fp32", "1.0"},
		{"BattyBirdNET-Belgium-256kHz_b8_fp32.onnx", "fp32-b8", "2.0"},
	} {
		t.Run(tc.variantID, func(t *testing.T) {
			t.Parallel()
			subdir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(subdir, tc.modelFile), []byte("old"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(subdir, belgiumTestLabelsFile), []byte("labels"), 0o600))

			im, ok := scanVariantEntry(&entry, subdir, tc.modelFile)
			require.True(t, ok, "the older build file is recognised as an install")
			assert.Equal(t, tc.variantID, im.VariantID)
			assert.Equal(t, tc.version, VariantVersion(&entry, im.VariantID))

			next, ok := VariantUpdate(&entry, im.VariantID)
			require.True(t, ok, "the older build is offered an update")
			assert.Equal(t, "fp32-b9", next.ID)
			assert.Equal(t, "3.0", VariantVersion(&entry, next.ID))
		})
	}

	_, ok = VariantUpdate(&entry, "fp32-b9")
	assert.False(t, ok, "build 9 has no update")
}
