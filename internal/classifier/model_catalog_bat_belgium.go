package classifier

// batBelgiumCatalogEntry returns the BattyBirdNET Belgium entry. Its head and
// labels are hosted in their own Hugging Face repo; only the shared embeddings
// file comes from the BattyBirdNET repo.
//
// Each build has its own model file name, so an installed older build is
// recognised by its file and offered the current one as an update. The labels
// file is the same in every build.
func batBelgiumCatalogEntry() CatalogEntry {
	const (
		id           = "battybirdnet-belgium"
		region       = "Belgium"
		author       = "alexbelgium"
		repo         = author + "/BattyBirdNET-Belgium"
		modelCard    = "https://huggingface.co/" + repo
		speciesCount = 17
		labelsFile   = "BattyBirdNET-Belgium-256kHz_Labels.txt"
		labelsSHA256 = "3cc2fe3d692c1aa63b9e5ce67ce873486ac481f1b1ebf0cd0b18f91cb3f3257f"
		labelsSize   = 665
		// Build 10, the offered build.
		modelFile   = "BattyBirdNET-Belgium-256kHz_b10_fp32.onnx"
		modelSHA256 = "3065da1b1c19ce96ac78ce7e206428ddd57b1a0d0f335526bb491d6e53e80696"
		modelSize   = 6487433
		// Build 9, published before build 10.
		b9ModelFile   = "BattyBirdNET-Belgium-256kHz_b9_fp32.onnx"
		b9ModelSHA256 = "e52c605953911699e5b55c0091926f723683df5733cf5624af63da6b008ff35b"
		b9ModelSize   = 6487433
		// Build 8, published before build 9.
		b8ModelFile   = "BattyBirdNET-Belgium-256kHz_b8_fp32.onnx"
		b8ModelSHA256 = "cd73199d8c17f2c4d28e43536a1505b761d3b45b016e706d964aae543a89d42d"
		b8ModelSize   = 5420425
		// Build 6, published before build 8 under the unversioned file name.
		b6ModelFile   = "BattyBirdNET-Belgium-256kHz_fp32.onnx"
		b6ModelSHA256 = "9d3eb1a59c6d5fd2cbc017217fa77be1f73517fe4753edbd74d0e26f2b6ff141"
		b6ModelSize   = 5335379
	)
	// The local name is the one the other BattyBirdNET entries use, so existing
	// installs share the file.
	embeddings := CatalogFile{
		RemotePath:      "birdnet-v2.4-embeddings-fp32-dfttrunc.onnx",
		LocalName:       "birdnet-v24-embeddings.onnx",
		Role:            RoleEmbeddings,
		SHA256:          embeddingsSHA256,
		SizeBytes:       embeddingsSizeBytes,
		HuggingFaceRepo: "tphakala/BattyBirdNET-onnx",
	}
	files := func(model, sha string, size int64) []CatalogFile {
		return []CatalogFile{
			{RemotePath: model, LocalName: model, Role: RoleModel, SHA256: sha, SizeBytes: size},
			{RemotePath: labelsFile, LocalName: labelsFile, Role: RoleLabels, SHA256: labelsSHA256, SizeBytes: labelsSize},
			embeddings,
		}
	}
	return CatalogEntry{
		ID:   id,
		Name: "BattyBirdNET " + region,
		Description: "Bat species detection for " + region + ". Based on BattyBirdNET by R. D. Zinck and BirdNET v2.4. " +
			"Data and credits are documented on the Hugging Face model card. Scores are meant for the default bat detection threshold (0.5).",
		Author:          author,
		License:         "CC-BY-NC-SA-4.0",
		CommercialUse:   false,
		Category:        CategoryBat,
		Region:          region,
		SpeciesCount:    speciesCount,
		Version:         "4.0",
		RegistryID:      RegistryIDBat,
		RequiresONNX:    true,
		UpstreamURL:     modelCard,
		HuggingFaceRepo: repo,
		// Files stays empty: the catalog layer resolves it from the default variant.
		Variants: []CatalogVariant{
			{
				ID:           "fp32-b10",
				Precision:    "fp32",
				SpeciesCount: speciesCount,
				Default:      true,
				Files:        files(modelFile, modelSHA256, modelSize),
			},
			{
				// Build 9, kept so an installed build 9 is still recognised and
				// offered build 10.
				ID:           "fp32-b9",
				Precision:    "fp32",
				SpeciesCount: speciesCount,
				Legacy:       true,
				SupersededBy: "fp32-b10",
				Version:      "3.0",
				Files:        files(b9ModelFile, b9ModelSHA256, b9ModelSize),
			},
			{
				// Build 8, kept so an installed build 8 is still recognised and
				// offered build 10.
				ID:           "fp32-b8",
				Precision:    "fp32",
				SpeciesCount: speciesCount,
				Legacy:       true,
				SupersededBy: "fp32-b10",
				Version:      "2.0",
				Files:        files(b8ModelFile, b8ModelSHA256, b8ModelSize),
			},
			{
				// Build 6, kept so an installed build 6 is still recognised and
				// offered build 10. An update is a single step to a non-legacy
				// variant, so it points at build 10 directly.
				ID:           "fp32",
				Precision:    "fp32",
				SpeciesCount: speciesCount,
				Legacy:       true,
				SupersededBy: "fp32-b10",
				Version:      "1.0",
				Files:        files(b6ModelFile, b6ModelSHA256, b6ModelSize),
			},
		},
	}
}
