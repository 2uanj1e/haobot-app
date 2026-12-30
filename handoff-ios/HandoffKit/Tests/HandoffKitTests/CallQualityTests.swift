import Foundation
import Testing
@testable import HandoffKit

private func live(_ quality: String?) throws -> LiveCall {
    let extra = quality.map { ",\"quality\":\($0)" } ?? ""
    return try API.decode(Data("{\"id\":1,\"incoming\":true,\"state\":\"active\",\"number\":\"10086\",\"recordId\":1\(extra)}".utf8))
}

@Test func whoseSignalIsBad() throws {
    typealias Level = CallQuality.Level
    for (quality, link, level, note) in [
        (nil, nil, nil, nil),
        (nil, .good, nil, nil), // an older gateway, or a call of the module's own: nobody knows the rest
        (nil, .fair, .fair, "你这边信号不稳"),
        (#"{"line":"good"}"#, nil, .good, nil),
        (#"{"line":"good"}"#, .good, .good, nil),
        (#"{"line":"good"}"#, .poor, .poor, "你这边信号很差"),
        (#"{"line":"good","phone":"poor"}"#, .fair, .poor, "你这边信号很差"),
        (#"{"line":"fair","side":"peer"}"#, .good, .fair, "对方信号不稳"),
        (#"{"line":"poor","side":"peer"}"#, .good, .poor, "对方信号很差"),
        (#"{"line":"poor","side":"home"}"#, nil, .poor, "家里网关信号很差"),
        (#"{"line":"fair"}"#, .good, .fair, "线路信号不稳"),
        (#"{"line":"fair","side":"peer"}"#, .poor, .poor, "你这边和对方信号都不好"),
        (#"{"line":"poor","side":"home","phone":"fair"}"#, nil, .poor, "你这边和家里网关信号都不好"),
        // Words of a later gateway.
        (#"{"line":"splendid","side":"moon"}"#, nil, nil, nil),
        (#"{"line":"poor","side":"moon"}"#, nil, .poor, "线路信号很差"),
        // Nothing that makes no sense costs us the call.
        (#""good""#, nil, nil, nil), (#"{"gone":"yes"}"#, nil, nil, nil), ("7", .poor, .poor, "你这边信号很差"),
    ] as [(String?, Level?, Level?, String?)] {
        let reception = CallReception(try live(quality).quality, link: link)
        #expect(reception?.level == level && reception?.note == note && reception?.isGone != true,
                "\(quality ?? "nothing"), \(String(describing: link))")
    }
    for (side, note) in [(#""side":"peer","#, "听不到对方了，对方可能已断线"), (#""side":"home","#, "听不到对方了，家里网关信号很差"),
                         ("", "听不到对方了，电话可能已断")] {
        let gone = CallReception(try live("{\"line\":\"good\",\(side)\"gone\":true}").quality, link: .poor)
        #expect(gone?.isGone == true && gone?.note == note)
    }
}

/// Feeds a meter frames, 20 ms apart unless said otherwise.
private struct Arrivals {
    var meter = ArrivalMeter()
    var now = ContinuousClock.now

    /// Returns the level after every second.
    mutating func seconds(_ n: Int, stop: Duration = .zero) -> [CallQuality.Level?] {
        (0..<n).map { _ in
            for _ in 0..<Int((.seconds(1) - stop) / .milliseconds(20)) {
                now += .milliseconds(20)
                meter.frame(at: now)
            }
            // What was held up comes at once.
            now += stop
            for _ in 0..<Int(stop / .milliseconds(20)) { meter.frame(at: now) }
            return meter.level
        }
    }
}

@Test func arrivalLevels() {
    var a = Arrivals()
    #expect(a.seconds(5).compactMap(\.self) == [.good, .good, .good])
    // What the player has in store covers a short wait.
    #expect(a.seconds(10, stop: .milliseconds(180)).allSatisfy { $0 == .good })
    let sinking = a.seconds(6, stop: .milliseconds(500))
    #expect(sinking.last == .poor)
    #expect(sinking[3] != .good)
    let rising = a.seconds(20)
    #expect(rising[8] == .poor)
    #expect(rising.last == .good)
}

/// One bad moment does not show, however bad and at whatever time; several do.
@Test func oneBadMomentIsNoTrouble() {
    for before in [0, 1, 2, 10] {
        for stop in [300, 600, 960] {
            var a = Arrivals()
            let levels = a.seconds(before) + a.seconds(1, stop: .milliseconds(stop)) + a.seconds(15)
            #expect(levels.allSatisfy { $0 == nil || $0 == .good } && levels.last == .good, "\(stop) ms after \(before) s")
        }
    }
    var a = Arrivals()
    _ = a.seconds(6)
    let levels = (0..<4).flatMap { _ in a.seconds(1, stop: .milliseconds(500)) + a.seconds(1) }
    #expect(levels.contains(.poor))
    // Longer stops, now and then.
    a = Arrivals()
    let stops = (0..<4).flatMap { _ in
        a.now += .milliseconds(2500)
        return a.seconds(6)
    }
    #expect(stops.contains(.poor))
    a = Arrivals()
    #expect(a.seconds(7, stop: .milliseconds(500)).last == .poor) // from the start
}

@Test func onePauseIsNoTrouble() {
    var a = Arrivals()
    _ = a.seconds(6)
    a.now += .seconds(60)
    a.meter.pause() // as when the call was on hold, or its sound reconnected
    #expect(a.seconds(8).allSatisfy { $0 == .good })
}
