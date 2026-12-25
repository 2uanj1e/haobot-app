// AudioWorklet processors bridging the browser to call audio: 16-bit
// little-endian mono PCM in 20 ms frames. A module's call is 8 kHz, one the
// gateway takes itself 16 kHz; the size of a frame tells which. With Opus it is
// 48 kHz, and the player gets floats from the decoder.
// Served as a plain file so the strict CSP (script-src 'self') allows it.

// Resampler converts a stream between two rates with one low-pass filter, a
// windowed sinc cut off just below half the lower rate, as package pcm of the
// gateway does. It keeps its state, so the pieces join without a seam.
class Resampler {
  constructor(from, to) {
    let a = from;
    let b = to;
    while (b) [a, b] = [b, a % b];
    this.up = to / a; // to/from in lowest terms
    this.down = from / a;
    const n = 32 * Math.max(this.up, this.down) + 1;
    const cut = (0.45 * Math.min(from, to)) / (from * this.up);
    this.taps = new Float32Array(n);
    let sum = 0;
    for (let k = 0; k < n; k++) {
      const x = k - (n - 1) / 2;
      const w = (2 * Math.PI * k) / (n - 1);
      const h = x === 0 ? 2 * cut : Math.sin(2 * Math.PI * cut * x) / (Math.PI * x);
      this.taps[k] = h * (0.42 - 0.5 * Math.cos(w) + 0.08 * Math.cos(2 * w)); // Blackman
      sum += this.taps[k];
    }
    for (let k = 0; k < n; k++) this.taps[k] *= this.up / sum;
    this.hist = new Float32Array(Math.floor((n - 1) / this.up)); // the last samples so far
    this.at = 0; // of the next output, in taps after the first new sample
  }

  convert(input) {
    const old = this.hist.length;
    const buf = new Float32Array(old + input.length);
    buf.set(this.hist);
    buf.set(input, old);
    const end = input.length * this.up;
    const out = new Float32Array(Math.max(0, Math.ceil((end - this.at) / this.down)));
    for (let n = 0; n < out.length; n++, this.at += this.down) {
      // Between the samples of the input lie up-1 zeros, which are skipped.
      let acc = 0;
      for (let k = this.at % this.up, i = old + Math.floor(this.at / this.up); k < this.taps.length; k += this.up, i--) {
        acc += this.taps[k] * buf[i];
      }
      out[n] = acc;
    }
    this.at -= end;
    this.hist = buf.slice(input.length);
    return out;
  }
}

// pcm-player plays frames posted to its port. A jitter buffer absorbs
// network and USB bursts; when it grows too long the oldest audio is dropped
// so the delay stays low. Starting and stopping fade over a few
// milliseconds: a hard cut to silence is what sounds like a "pop".
const FADE = 96; // output samples, about 2 ms

class PcmPlayer extends AudioWorkletProcessor {
  constructor() {
    super();
    this.buf = new Float32Array(sampleRate * 2); // 2 s ring buffer
    this.read = 0;
    this.write = 0;
    this.playing = false;
    this.gain = 0; // 0..1, ramps for fades
    this.last = 0; // last sample played, faded out on underrun
    this.target = Math.round(sampleRate * 0.1); // start playing with 100 ms buffered
    this.max = sampleRate * 0.4; // never lag more than 400 ms
    this.rate = 0; // of the frames
    this.port.onmessage = (e) => {
      const decoded = e.data instanceof Float32Array;
      const pcm = decoded ? e.data : Float32Array.from(new Int16Array(e.data), (v) => v / 32768);
      const rate = decoded ? 48000 : pcm.length === 320 ? 16000 : 8000;
      if (rate !== this.rate) {
        this.rate = rate;
        this.resampler = new Resampler(rate, sampleRate);
      }
      const heard = this.resampler.convert(pcm);
      for (let i = 0; i < heard.length; i++) {
        this.buf[this.write] = heard[i];
        this.write = (this.write + 1) % this.buf.length;
      }
      if (this.available() > this.max) {
        this.read = (this.write - this.target + this.buf.length) % this.buf.length;
      }
    };
  }

  available() {
    return (this.write - this.read + this.buf.length) % this.buf.length;
  }

  process(_inputs, outputs) {
    const out = outputs[0][0];
    if (!this.playing && this.available() >= this.target) this.playing = true;
    for (let i = 0; i < out.length; i++) {
      if (this.playing && this.available() < 1) this.playing = false; // underrun
      if (this.playing) {
        this.last = this.buf[this.read];
        this.read = (this.read + 1) % this.buf.length;
        this.gain = Math.min(1, this.gain + 1 / FADE);
      } else {
        // Hold the last value while fading out instead of jumping to zero.
        this.gain = Math.max(0, this.gain - 1 / FADE);
      }
      out[i] = this.last * this.gain;
    }
    for (let c = 1; c < outputs[0].length; c++) outputs[0][c].set(out);
    return true;
  }
}

// pcm-recorder turns microphone input into 20 ms frames of PCM, at 8 kHz or
// the rate last posted to its port.
class PcmRecorder extends AudioWorkletProcessor {
  constructor() {
    super();
    this.use(8000);
    this.port.onmessage = (e) => {
      if (e.data !== this.rate) this.use(e.data);
    };
  }

  use(rate) {
    this.rate = rate;
    this.resampler = new Resampler(sampleRate, rate);
    this.frame = new Int16Array(rate / 50);
    this.n = 0;
  }

  process(inputs) {
    const input = inputs[0][0];
    if (!input) return true;
    for (const s of this.resampler.convert(input)) {
      const v = Math.max(-1, Math.min(1, s));
      this.frame[this.n++] = v < 0 ? v * 32768 : v * 32767;
      if (this.n === this.frame.length) {
        const out = this.frame.slice().buffer;
        this.port.postMessage(out, [out]);
        this.n = 0;
      }
    }
    return true;
  }
}

registerProcessor("pcm-player", PcmPlayer);
registerProcessor("pcm-recorder", PcmRecorder);
