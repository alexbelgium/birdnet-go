package classifier

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tphakala/birdnet-go/internal/inference/onnx"
)

const (
	belgiumTestLabelsFile = "BattyBirdNET-Belgium-256kHz_Labels.txt"
	belgiumTestNoiseLabel = "noise"
	belgiumTestSpecies    = 21
	belgiumTestClasses    = 22
)

func TestBatBelgiumCatalogEntry(t *testing.T) {
	t.Parallel()

	const (
		catalogID    = "battybirdnet-belgium"
		repo         = "alexbelgium/BattyBirdNET-Belgium"
		modelFile    = "BattyBirdNET-Belgium-256kHz_fp32.onnx"
		modelSize    = 5360999
		modelSHA256  = "dbfc88a53e10249b3a8681190758c08a2225cee850f684ee026caeae84bae6f3"
		labelsSize   = 788
		labelsSHA256 = "fd92c8d9c28864c9bc15927562982ccff10cb7b15f13f9d04ff478aa045ffcac"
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
	assert.Contains(t, entry.Description, "Recommended BattyBirdNET detection threshold is 0.7.")
	assert.Empty(t, entry.Variants)
	assert.Equal(t, []RepoDocument{{Repo: repo, Kind: "license", URL: licenseURL}}, EntryDocuments(&entry))

	labelsPath := filepath.Join("testdata", belgiumTestLabelsFile)
	labelsData, err := os.ReadFile(labelsPath)
	require.NoError(t, err)
	assert.Len(t, labelsData, labelsSize)
	assert.Equal(t, labelsSHA256, fmt.Sprintf("%x", sha256.Sum256(labelsData)))

	labels, err := onnx.LoadLabels(labelsPath)
	require.NoError(t, err)
	require.Len(t, labels, belgiumTestClasses)
	assert.Equal(t, belgiumTestNoiseLabel, labels[len(labels)-1], "noise is the last output")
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
