import Accelerate
import Foundation

/// Independent on-device hint for downlinks with sustained changing pitched
/// sounds. No reference recording is needed. Only retain a rolling sequence
/// of dominant bins, never voice samples beyond the current 64 ms window.
struct QueueTonePattern {
    private let fft = vDSP.FFT(log2n: 10, radix: .radix2, ofType: DSPSplitComplex.self)
    private let window = vDSP.window(ofType: Float.self, usingSequence: .hanningNormalized, count: 1024, isHalfWindow: false)
    private var pending = [Float]()
    private var notes = [Int]()
    private var real = [Float](repeating: 0, count: 512)
    private var imag = [Float](repeating: 0, count: 512)
    private var outputR = [Float](repeating: 0, count: 512)
    private var outputI = [Float](repeating: 0, count: 512)

    mutating func add(_ samples: [Float]) -> Bool {
        pending.append(contentsOf: samples)
        guard let fft, pending.count >= 1024 else { return false }
        for i in 0..<512 {
            real[i] = pending[2*i] * window[2*i]
            imag[i] = pending[2*i+1] * window[2*i+1]
        }
        pending.removeFirst(1024)
        real.withUnsafeMutableBufferPointer { r in
            imag.withUnsafeMutableBufferPointer { im in
                outputR.withUnsafeMutableBufferPointer { or in
                    outputI.withUnsafeMutableBufferPointer { oi in
                        let input = DSPSplitComplex(realp:r.baseAddress!, imagp:im.baseAddress!)
                        var out = DSPSplitComplex(realp:or.baseAddress!, imagp:oi.baseAddress!)
                        fft.forward(input:input, output:&out)
                    }
                }
            }
        }
        var best = 0
        var energy: Float = 0, peak: Float = 0
        var top = [Float](repeating: 0, count: 5)
        for i in 9..<205 { // 141–3188 Hz
            let power = outputR[i] * outputR[i] + outputI[i] * outputI[i]
            energy += power
            if power > peak { peak = power; best = i }
            if power > top[0] { top[0] = power; top.sort() }
        }
        let tonal = energy > 7 && top.reduce(0, +) > energy * 0.5
        notes.append(tonal ? best : 0)
        if notes.count > 144 { notes.removeFirst() }
        guard notes.count == 144, tonal else { return false }
        var sustained = 0, voiced = 0
        var distribution = [Int:Int]()
        var previous = 0
        for n in notes {
            if n > 0 {
                voiced += 1
                if previous > 0 && abs(n-previous) <= 1 {
                    sustained += 1
                    distribution[n/3,default:0] += 1
                }
            }
            previous = n
        }
        // 9.2 s history. Reject silence, speech-like churn, periodic ringing
        // and a stationary beep. This path can only offer, never act.
        return voiced >= 122 && sustained >= 68 &&
            distribution.values.filter { $0 >= 4 }.count >= 5 &&
            (distribution.values.max() ?? 0) <= sustained / 2
    }
}
