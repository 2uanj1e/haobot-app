import Foundation
import Synchronization

public final class JitterBuffer: Sendable {
    private struct Queue {
        var frames: [Data] = []
        var playing = false
        var dropped = 0
        var underruns = 0
    }

    private let queue: Mutex<Queue>
    private let start: Int
    private let limit: Int
    private let silence: Data

    /// `silence` is what `pull` gives while there is nothing to play.
    public init(start: Int = 3, limit: Int = 10, silence: Data) {
        precondition(start > 0 && start <= limit)
        self.silence = silence
        self.start = start
        self.limit = limit
        var initial = Queue()
        initial.frames.reserveCapacity(limit)
        queue = Mutex(initial)
    }

    public var dropped: Int { queue.withLock { $0.dropped } }
    public var underruns: Int { queue.withLock { $0.underruns } }

    public func push(_ frame: Data) {
        queue.withLock {
            if $0.frames.count == limit {
                $0.frames.removeFirst()
                $0.dropped += 1
            }
            $0.frames.append(frame)
            if $0.frames.count >= start { $0.playing = true }
        }
    }

    public func pull() -> Data {
        queue.withLock {
            guard $0.playing else { return silence }
            guard !$0.frames.isEmpty else {
                $0.playing = false
                $0.underruns += 1
                return silence
            }
            return $0.frames.removeFirst()
        }
    }
}
