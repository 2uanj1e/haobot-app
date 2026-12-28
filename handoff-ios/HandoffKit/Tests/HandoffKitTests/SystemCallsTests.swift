import Foundation
import Testing
@testable import HandoffKit

@MainActor @Suite struct SystemCallsTests {
    private func liveCall(_ number: String, name: String? = nil, incoming: Bool = true,
                          state: String = "active", recordID: Int = 1, generation: String = "g1") -> LiveCall {
        let data = try! JSONSerialization.data(withJSONObject: [
            "generation": generation,
            "id": recordID,
            "incoming": incoming,
            "state": state,
            "number": number,
            "recordId": recordID,
            "name": name as Any,
        ])
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = .iso8601
        return try! decoder.decode(LiveCall.self, from: data)
    }

    @Test func outgoingAndHangup() {
        let system = SystemCalls()
        let start = system.update(.connecting(cardID: "c1", number: "13900000002"))
        guard start.count == 1, case let .start(id, "13900000002", _, true) = start[0] else {
            Issue.record("expected start, got \(start)"); return
        }
        let connected = system.update(.active(cardID: "c1", call: liveCall("13900000002", incoming: false, recordID: 10)))
        #expect(connected == [.connected(id)])
        system.requestedHangup(id)
        #expect(system.update(.idle) == [.end(id, reason: .local)])
    }

    @Test func holdAndSwapTwoCalls() throws {
        let system = SystemCalls()
        let first = liveCall("13900000003", name: "张师傅", recordID: 1, generation: "g1")
        let cmds1 = system.sync(phase: .active(cardID: "c1", call: first), held: nil, waiting: nil)
        let id1 = try #require(system.systemID(cardID: "c1", recordID: 1))
        #expect(cmds1 == [.start(id1, number: "13900000003", name: "张师傅", outgoing: false), .connected(id1)])

        // Hold first and bring up second.
        let firstHeld = liveCall("13900000003", name: "张师傅", state: "held", recordID: 1, generation: "g1")
        let second = liveCall("13900000004", name: "老王", state: "active", recordID: 2, generation: "g2")
        let cmds2 = system.sync(phase: .active(cardID: "c1", call: second),
                                held: .init(cardID: "c1", call: firstHeld), waiting: nil)
        let id2 = try #require(system.systemID(cardID: "c1", recordID: 2))
        #expect(cmds2 == [
            .setHeld(id1, onHold: true),
            .start(id2, number: "13900000004", name: "老王", outgoing: false),
            .connected(id2),
        ])

        // Swap: hold second before unholding first.
        let secondHeld = liveCall("13900000004", name: "老王", state: "held", recordID: 2, generation: "g2")
        let swap = system.sync(phase: .active(cardID: "c1", call: first),
                               held: .init(cardID: "c1", call: secondHeld), waiting: nil)
        #expect(swap == [.setHeld(id2, onHold: true), .setHeld(id1, onHold: false)])

        // End held call while keeping active call.
        let endHeld = system.sync(phase: .active(cardID: "c1", call: first), held: nil, waiting: nil)
        #expect(endHeld == [.end(id2, reason: .remote)])
        #expect(system.contains(id1))
        #expect(!system.contains(id2))
    }

    @Test func startSecondCallWhileHolding() throws {
        let system = SystemCalls()
        let first = liveCall("13900000003", name: "张师傅", recordID: 1, generation: "g1")
        _ = system.sync(phase: .active(cardID: "c1", call: first), held: nil, waiting: nil)
        let id1 = try #require(system.systemID(cardID: "c1", recordID: 1))

        let firstHeld = liveCall("13900000003", name: "张师傅", state: "held", recordID: 1, generation: "g1")
        let cmds = system.sync(phase: .connecting(cardID: "c1", number: "13900000004"),
                               held: .init(cardID: "c1", call: firstHeld), waiting: nil)
        guard cmds.count == 2,
              case let .setHeld(heldID, true) = cmds[0],
              case .start(_, "13900000004", _, true) = cmds[1] else {
            Issue.record("expected hold then start, got \(cmds)"); return
        }
        #expect(heldID == id1)
    }

    @Test func loneHeldCallStartsThenHolds() throws {
        let system = SystemCalls()
        let firstHeld = liveCall("13900000003", name: "张师傅", state: "held", recordID: 1, generation: "g1")
        let cmds = system.sync(phase: .active(cardID: "c1", call: firstHeld), held: nil, waiting: nil)
        let id1 = try #require(system.systemID(cardID: "c1", recordID: 1))
        #expect(cmds == [
            .start(id1, number: "13900000003", name: "张师傅", outgoing: false),
            .connected(id1),
            .setHeld(id1, onHold: true),
        ])
    }

    @Test func switchingDefersHoldChurn() throws {
        let system = SystemCalls()
        let first = liveCall("13900000003", name: "张师傅", recordID: 1, generation: "g1")
        let secondHeld = liveCall("13900000004", name: "老王", state: "held", recordID: 2, generation: "g2")
        _ = system.sync(phase: .active(cardID: "c1", call: first),
                        held: .init(cardID: "c1", call: secondHeld), waiting: nil)
        let second = liveCall("13900000004", name: "老王", state: "active", recordID: 2, generation: "g2")
        let firstHeld = liveCall("13900000003", name: "张师傅", state: "held", recordID: 1, generation: "g1")
        let cmds = system.sync(phase: .active(cardID: "c1", call: second),
                               held: .init(cardID: "c1", call: firstHeld), waiting: nil, switching: true)
        #expect(cmds.isEmpty)
    }

    @Test func startGateAndReset() async throws {
        let start = SystemCallStart(timeout: .seconds(2))
        let task = Task { try await start.wait() }
        await Task.yield()
        start.accept()
        start.activate()
        #expect(try await task.value == .system)
        #expect(start.providerReset())

        let refused = SystemCallStart(timeout: .seconds(2))
        let task2 = Task { try await refused.wait() }
        await Task.yield()
        refused.refuse()
        #expect(try await task2.value == .app)
        #expect(!refused.providerReset())
    }

    @Test func theSecondCallKeepsTheDialedOne() throws {
        let system = SystemCalls()
        let dialing = CallCenter.Phase.connecting(cardID: "c1", number: "10086")
        let waiting = CallCenter.WaitingCall(cardID: "c1", call: liveCall("13900000003", name: "李四", state: "waiting", recordID: 43, generation: "g2"), aiAt: nil, silent: false)
        _ = system.sync(phase: dialing, held: nil, waiting: nil)
        let out = try #require(system.currentID)
        #expect(system.sync(phase: dialing, held: nil, waiting: waiting).isEmpty)
        #expect(system.sync(phase: dialing, held: nil, waiting: nil).isEmpty)
        #expect(system.contains(out))
    }
}
