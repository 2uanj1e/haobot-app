"""Regenerate the 5-second mono ringtone with the system audio converter."""
import math
from pathlib import Path
import struct
import subprocess
import tempfile
import wave

rate = 8000
destination = Path(__file__).resolve().parents[1] / "Handoff/Resources/ring.caf"
destination.parent.mkdir(exist_ok=True)
with tempfile.TemporaryDirectory(dir=destination.parent) as folder:
    source = Path(folder) / "ring.wav"
    with wave.open(str(source), "wb") as wav:
        wav.setparams((1, 2, rate, 0, "NONE", ""))
        wav.writeframes(b"".join(struct.pack("<h", round(12000 * math.sin(2 * math.pi * 450 * i / rate)))
                                 for i in range(rate)) + bytes(4 * rate * 2))
    target = Path(folder) / "ring.caf"
    subprocess.run(["afconvert", "-f", "caff", "-d", "LEI16", source, target], check=True)
    target.replace(destination)
