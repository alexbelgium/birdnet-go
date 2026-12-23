package classifier

// bsgBatBelgiumCatalogEntry returns the BSG-BAT Belgium entry: BSG-BAT v0.21 r1
// fine-tuned on Belgian recordings (17 species plus Background). It runs on the
// BSG-BAT path (same front end and input), so it installs into the BSG-BAT model
// and label paths; the 17 + 1 outputs are read from its label file.
//
// Each version has its own model file name, so an installed older version is
// recognised by its model file and offered the current one as an update. Every
// version uses version 1's labels file (identical content; the Hugging Face repo
// also carries a v2-named copy): a variant swap rewrites only the model path, so
// a labels file renamed between versions would leave the configured label path
// pointing at a file the swap deletes.
func bsgBatBelgiumCatalogEntry() CatalogEntry {
	const (
		id           = "bsg-bat-belgium"
		author       = "alexbelgium"
		repo         = author + "/BSG-BAT-Belgium"
		modelCard    = "https://huggingface.co/" + repo
		speciesCount = 17
		labelsFile   = "BSG-BAT-Belgium-E2full_fp32_Labels.txt"
		labelsSHA256 = "d90684af4edbea28eab799418f82e3f7b9f162642c19c0271e977b6f31216a37"
		labelsSize   = 676
		// Version 2, the offered version.
		modelFile   = "BSG-BAT-Belgium-v2_fp32.onnx"
		modelSHA256 = "d876d4880e7997b37c6ee6ab7ec0272065a86f1f582003ffcb63a30c9c999a66"
		modelSize   = 83097638
		// Version 1 (E2-full), published before version 2.
		v1ModelFile   = "BSG-BAT-Belgium-E2full_fp32.onnx"
		v1ModelSHA256 = "dee82af51e0b69508e75b318013fee0329505a277ec1cb0d394e80f08cde30c0"
		v1ModelSize   = 83097638
	)
	files := func(model, sha string, size int64) []CatalogFile {
		return []CatalogFile{
			{RemotePath: model, LocalName: model, Role: RoleModel, SHA256: sha, SizeBytes: size},
			{RemotePath: labelsFile, LocalName: labelsFile, Role: RoleLabels, SHA256: labelsSHA256, SizeBytes: labelsSize},
		}
	}
	return CatalogEntry{
		ID:   id,
		Name: "BSG-BAT Belgium",
		Description: "BSG-BAT (bsg-bat team, https://doi.org/10.5281/zenodo.15495676) fine-tuned for 17 Belgian bat species. " +
			"Experimental. It needs a capture rate of at least 192 kHz. Suggested starting thresholds for version 2 (from " +
			"cross-validation, not yet checked on the final weights): 0.87 in general, " +
			"about 0.83 as calibrated on the author's own 192 kHz recorders. For E. serotinus, BattyBirdNET Belgium " +
			"remains more reliable. Data, credits and limits are documented on the Hugging Face model card.",
		Author:          author,
		License:         "CC-BY-NC-SA-4.0",
		CommercialUse:   false,
		Category:        CategoryBat,
		Region:          "Belgium",
		Channel:         ChannelExperimental,
		SpeciesCount:    speciesCount,
		Version:         "2.0",
		RegistryID:      RegistryIDBSGBat,
		RequiresONNX:    true,
		UpstreamURL:     modelCard,
		HuggingFaceRepo: repo,
		// Files stays empty: the catalog layer resolves it from the default variant.
		Variants: []CatalogVariant{
			{
				ID:           "fp32-v2",
				Precision:    "fp32",
				SpeciesCount: speciesCount,
				Default:      true,
				Files:        files(modelFile, modelSHA256, modelSize),
			},
			{
				// Version 1, kept so an installed version 1 is still recognised
				// and offered version 2.
				ID:           "fp32",
				Precision:    "fp32",
				SpeciesCount: speciesCount,
				Legacy:       true,
				SupersededBy: "fp32-v2",
				Version:      "1.0",
				Files:        files(v1ModelFile, v1ModelSHA256, v1ModelSize),
			},
		},
	}
}
