# Licences

What earshot uses that is not ours. All of it may be used privately and commercially. Checked
2026-12-29. None of it is in this repository: Swift fetches the code when building, and FluidAudio
fetches the models from Hugging Face the first time each is needed, or all at once with `earshot models`.

## Code

| What | Licence | Source |
|---|---|---|
| FluidAudio 0.18.8 | Apache-2.0 | <https://github.com/FluidInference/FluidAudio> |
| fastcluster, inside FluidAudio | BSD 2-clause | <https://danifold.net/fastcluster.html> |
| VBx, inside FluidAudio | Apache-2.0 | <https://github.com/BUTSpeechFIT/VBx> |

FluidAudio also names NemoTextProcessing. Swift downloads it, but earshot leaves it out of the program.

## Models

They are kept in `~/Library/Application Support/ondeck/earshot/Models`.

| Used for | Model | Size | Licence | Core ML version | Original |
|---|---|---|---|---|---|
| Is there speech | Silero VAD 6.2.1 | 1 MB | MIT | [silero-vad-coreml](https://huggingface.co/FluidInference/silero-vad-coreml) | [snakers4/silero-vad](https://github.com/snakers4/silero-vad) |
| Whose voice | WeSpeaker ResNet34-LM, `wespeaker_v2` | 13 MB with the next | CC-BY-4.0 | [speaker-diarization-coreml](https://huggingface.co/FluidInference/speaker-diarization-coreml) | [pyannote/wespeaker-voxceleb-resnet34-LM](https://huggingface.co/pyannote/wespeaker-voxceleb-resnet34-LM) |
| Loaded with it, only for its shape | pyannote segmentation 3.0 | | MIT, © 2023 CNRS | the same | [pyannote/segmentation-3.0](https://huggingface.co/pyannote/segmentation-3.0) |
| What was said, in English | Parakeet TDT 0.6B v2 | 451 MB | CC-BY-4.0 | [parakeet-tdt-0.6b-v2-coreml](https://huggingface.co/FluidInference/parakeet-tdt-0.6b-v2-coreml) | [nvidia/parakeet-tdt-0.6b-v2](https://huggingface.co/nvidia/parakeet-tdt-0.6b-v2) |
| Game terms | Parakeet CTC 110M | 99 MB | CC-BY-4.0 | [parakeet-ctc-110m-coreml](https://huggingface.co/FluidInference/parakeet-ctc-110m-coreml) | [nvidia/parakeet-tdt_ctc-110m](https://huggingface.co/nvidia/parakeet-tdt_ctc-110m) |

- [CC-BY-4.0](https://creativecommons.org/licenses/by/4.0/) asks for credit. The Parakeet models are by
  NVIDIA, and the voice model is by WeSpeaker and pyannote. Fluid Inference converted all of these
  to Core ML, so they are modified versions.
- The page of the Core ML voice models calls their licence "scoped". Its
  [notice](https://huggingface.co/FluidInference/speaker-diarization-coreml/blob/main/NOTICE.md) gives the
  licences above for the two files used here.
- The page of the Core ML Parakeet CTC model says CC-BY-4.0 in its header and Apache-2.0 in its
  text. The original is CC-BY-4.0, so that is what counts here.
