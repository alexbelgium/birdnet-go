package conf

// BatGateConfig controls the signal check run before selected bat models. It skips
// windows with no ultrasonic event, or whose only events repeat at the mains
// period (interference locked to 50/60 Hz).
type BatGateConfig struct {
	Models      []string `yaml:"models" json:"models"`           // classifier registry IDs; empty disables the gate
	DryRun      bool     `yaml:"dryrun" json:"dryRun"`           // log what would be skipped, still run the models
	MainsHz     int      `yaml:"mainshz" json:"mainsHz"`         // mains frequency of the interference, 50 or 60
	Sensitivity string   `yaml:"sensitivity" json:"sensitivity"` // high, normal or low; anything else means normal
}
