// The phone's microphone, for hold to talk (webremote.html): passes its sound to
// the page in pieces of about a hundredth of a second. Served at
// /remote/talk-worklet.js, since a browser loads this kind of script from an
// address only. It gives out silence, so nothing is played.
class Talk extends AudioWorkletProcessor {
  constructor() {
    super();
    this.piece = new Float32Array(512);
    this.n = 0;
  }

  process(inputs) {
    const sound = inputs[0][0];
    for (let i = 0; sound && i < sound.length; i++) {
      this.piece[this.n++] = sound[i];
      if (this.n < this.piece.length) continue;
      this.port.postMessage(this.piece, [this.piece.buffer]);
      this.piece = new Float32Array(512);
      this.n = 0;
    }
    return true;
  }
}
registerProcessor('talk', Talk);
