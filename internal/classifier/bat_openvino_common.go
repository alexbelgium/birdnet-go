package classifier

import "github.com/tphakala/birdnet-go/internal/inference"

// prepareBatOpenVINO shares the host/device gate and runtime initialization for
// the spectrogram bat models. When OpenVINO is not used, ok is false and the selection
// decides (see openVINONotUsed): auto returns a nil error so the caller loads ORT, an
// explicit selection returns an *OpenVINORefusalError.
func prepareBatOpenVINO(backend, device, modelID, libraryPath string, outputIndex int) (plan openVINOPlan, ok bool, err error) {
	plan, ok, reason := openVINOPlanFor(backend, device, modelID, libraryPath, outputIndex)
	if !ok {
		return plan, false, openVINONotUsed(modelID, backend, device, device, reason, nil)
	}
	// Keep these graphs at f32 until parity is validated on genuine f16 hardware.
	// x86 CPUs may promote an f16 hint to f32, so CPU parity cannot validate f16.
	plan.precision = inference.OVPrecisionF32
	if err := inference.InitOpenVINO(libraryPath); err != nil {
		return plan, false, openVINOStepFailed(modelID, backend, device, plan.device, ovReasonInitFailed, err)
	}
	return plan, true, nil
}
