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
		modelFile    = "BattyBirdNET-Belgium-256kHz_fp32.onnx"
		modelSize    = 5335379
		modelSHA256  = "ac45e18a01d23b809dbabb7263e839f3f30cfa2947265b5106fc324b850d1173"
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
	assert.Empty(t, entry.Variants)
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
