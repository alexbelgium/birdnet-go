# BatSpot m09

BatSpot m09 classifies search-phase calls from European bats. The checkpoint is
by Smeele et al., _Biological Conservation_ 321 (2026), article 111975. The
weights are licensed CC BY 4.0. The ONNX file adapts the published PyTorch
checkpoint for ONNX Runtime. [Paper](https://doi.org/10.1016/j.biocon.2026.111975),
[weights](https://doi.org/10.5281/zenodo.18977979),
[ANIMAL-SPOT code](https://github.com/Hauechri/BatSpot),
[license](https://creativecommons.org/licenses/by/4.0/).

Install BatSpot in the AI Models gallery. The ONNX conversion by alexbelgium
and its labels are hosted on [Hugging Face](https://huggingface.co/alexbelgium/BatSpot).
Enable `batspot` and select it for an ultrasonic source capturing at 192 kHz or higher
(resampled to the model's 250 kHz; 256 kHz or more is recommended, since a
192 kHz capture carries nothing above 96 kHz). BatSpot shares the nighttime schedule in the `bat` settings.

For a manual install, set the model and [label](testdata/batspot/batspot_labels.txt)
paths in `config.yaml` or `/api/v2/settings/batspot` (`modelPath`, `labelPath`
and `threshold`).

```yaml
batspot:
  modelpath: /models/batspot_m09.onnx
  labelpath: /models/batspot_labels.txt
  threshold: 0.5
```

BatSpot uses a 1.010-second clip with a one-second step. The 10 ms overlap
preserves the 20 ms candidates that straddle a step boundary. The gate measures
STFT band power at a 10 ms hop over the model input's FFT bins (10–127, about
10–125 kHz, no Nyquist), skips digital silence and retains windows at least
6 dB above the clip median and above an absolute floor of -85 dBFS (so dither
in a mostly-zero clip cannot pass). It takes up to four ranked,
non-overlapping windows in one ONNX batch. A clip with no eligible calls skips
ONNX entirely, except the first one: the orchestrator warms up with a silent
clip, so BatSpot scores one zero row the first time to pay session allocation
and first-run latency at warm-up. Feeding buzz, noise and social calls contribute to softmax
normalization, and results report the maximum probability for each species.

There are at most 100 inexpensive STFT checks and four ONNX rows per second of
audio. At the export benchmark of about 63 ms per window on one Intel N150
thread, the four-row budget is about 250 ms of inference per second of audio,
plus the gate and preprocessing. The startup latency probe runs after warm-up and
measures the silence path.

The parity fixtures include a resampled window from the repository's weak bat
call recording, a synthetic frequency sweep, and silence. Their inputs and
expected scores were exported from the upstream PyTorch preprocessing and
checkpoint. The functional test accepts `BATSPOT_TEST_MODEL`,
`BATSPOT_TEST_LABELS` and `ONNX_TEST_ORT_LIB` and runs under the `onnx` build tag.

## m03 -> m09 cascade dry run

The published BatSpot pipeline runs two models: the m03 call detector (noise or
bat call, per 20 ms window) and then m09 on the windows m03 marks. BirdNET-Go
replaces m03 with the energy gate above. The cascade dry run measures what m03
would change, on real traffic, without changing any detection.

Switch it on with `cascadedryrun: true` under `batspot` in `config.yaml` (or
`cascadeDryRun` in `/api/v2/settings/batspot`); it is off by default and takes
effect on the next clip. The gallery installs `batspot_m03.onnx` next to the
m09 model; a manual install puts it in the same folder as `modelpath`.

For every clip whose top m09 score reaches the BatSpot threshold (per-species
threshold overrides are not applied), a background worker:

1. copies the clip and resamples it from 250 kHz to m03's native 192 kHz;
2. builds m03's input with the same ANIMAL-SPOT frontend (20 ms windows on a
   10 ms grid, FFT bins 1–126, about 1–95 kHz);
3. scores the windows four at a time, loudest in band first, and stops at the
   first window whose bat probability reaches BatSpot's 0.5;
4. writes one record to `logs/classifier.log`.

Clips below the threshold are not checked: the cascade only removes
detections, so it cannot differ from the live path on them. Like BatSpot,
the decision is per clip: m03 may find its call in a window other than the
ones the gate gave m09. The worker runs
on one thread outside the shared inference lock and holds at most two clips;
a clip arriving while both are busy is skipped and counted. Results, stored
detections and alerts are the same with the dry run on or off.

Each record is a JSON line with `"msg":"BatSpot cascade dry-run"`:

| Field                                      | Meaning                                                                                                                                         |
| ------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| `time`, `clip_scored_at`                   | when the record was written, and when m09 scored the clip                                                                                       |
| `cascade_decision`                         | `pass` when m03 finds a call anywhere in the clip, `reject` when it finds none, `unavailable` when m03 is not installed, `error` when it failed |
| `m09_species`, `m09_confidence`            | m09's top species and score                                                                                                                     |
| `m09_threshold`                            | the BatSpot threshold when the clip was scored                                                                                                  |
| `gate_windows`                             | windows the energy gate gave m09 (1 to 4)                                                                                                       |
| `m03_max_probability`                      | highest m03 bat probability among the scored windows                                                                                            |
| `m03_best_window_ms`                       | start of that window in the clip, in ms                                                                                                         |
| `m03_windows_scanned`, `m03_windows_total` | windows scored before the decision, and windows in the clip                                                                                     |
| `m03_elapsed`                              | resampling and m03 time for the clip                                                                                                            |
| `skipped_busy_total`                       | clips skipped so far because the worker was busy                                                                                                |

Match a record to a stored detection by species and time (`clip_scored_at`
falls within about a second of the detection's end). For example, the share of
m09 detections m03 would have removed, per species:

```bash
grep '"msg":"BatSpot cascade dry-run"' logs/classifier.log |
  jq -r '[.m09_species, .cascade_decision] | @tsv' | sort | uniq -c
```

m03 costs about 48 ms per window on one Intel N150 thread. A clip with a clear
call usually stops after one batch of four windows (about 0.2 s); a clip where
m03 finds nothing scores all 100 windows (about 5 s). With such clips
arriving more often than every 5 seconds the worker falls behind and
`skipped_busy_total` grows.
