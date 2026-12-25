import Foundation
import HandoffKit
import Testing

private func frame(_ byte: UInt8) -> Data { Data(repeating: byte, count: 640) }

@Test func capsDelay() {
    let b = JitterBuffer(start: 3, limit: 10, silence: frame(0))
    for i in 0..<25 { b.push(frame(UInt8(i))) }
    #expect(b.dropped == 15)
    #expect(b.pull().first == 15)
}

@Test func startsAfterThree() {
    let b = JitterBuffer(silence: frame(0))
    b.push(frame(1))
    b.push(frame(2))
    #expect(b.pull() == frame(0))
    #expect(b.underruns == 0)
    b.push(frame(3))
    #expect(b.pull() == frame(1))
}

@Test func underrunRebuffers() {
    let b = JitterBuffer(silence: frame(0))
    for i in 1...3 { b.push(frame(UInt8(i))) }
    for i in 1...3 { #expect(b.pull() == frame(UInt8(i))) }
    #expect(b.pull() == frame(0))
    #expect(b.underruns == 1)
    b.push(frame(4))
    b.push(frame(5))
    #expect(b.pull() == frame(0))
    #expect(b.underruns == 1)
    b.push(frame(6))
    #expect(b.pull() == frame(4))
}
