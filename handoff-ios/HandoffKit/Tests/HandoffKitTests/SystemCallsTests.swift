import Foundation
import HandoffKit
import Testing

@MainActor private final class SilentAudio: CallAudio {
    func prepareAppCall() throws {}
    func start(cardID: String, mic: Bool) async throws {}
    func setMic(_ on: Bool) {}
    func stop() {}
}

@MainActor struct SystemCallsTests {
    private func card(_ state: String, assistant: Bool = false) throws -> Card {
        try API.decode(Data("""
        {"id":"sim","calls":[{"id":1,"recordId":25,"state":"\(state)","incoming":true,
         "name":"张师傅","number":"13800001001"}],"assistant":{"active":\(assistant),"recordId":25}}
        """.utf8))
    }

    private func startID(_ commands: [SystemCallCommand]) throws -> UUID {
        guard case let .start(id, _, _, _) = commands.first else {
            throw MissingStart()
        }
        return id
    }
    private struct MissingStart: Error {}

    @Test(arguments: [true, false]) func answeredCall(local: Bool) async throws {
        let server = StubServer()
        defer { server.close() }
        let center = CallCenter(api: server.api, audio: SilentAudio(), rules: { nil })
        let system = center.systemCalls
        center.update([try card("incoming")])
        #expect(system.update(center.phase).isEmpty)
        server.reply()
        let answer = try #require(center.beginAnswer())
        let start = system.update(center.phase)
        let id = try startID(start)
        #expect(start == [.start(id, number: "13800001001", name: "张师傅", outgoing: false)])
        await answer.value
        center.update([try card("active")])
        #expect(system.update(center.phase) == [.connected(id)])
        if local {
            server.reply()
            await center.hangup()
            #expect(server.requests.last?.url?.path == "/api/devices/sim/call/hangup")
        }
        center.update([])
        #expect(center.phase == .ended("通话结束"))
        #expect(system.update(center.phase) == [.end(id, reason: local ? .local : .remote)])
        #expect(system.update(.idle).isEmpty)
    }

    @Test func dialedCall() throws {
        let system = SystemCalls()
        let connecting = CallCenter.Phase.connecting(cardID: "sim", number: "10086")
        let start = system.update(connecting)
        let id = try startID(start)
        #expect(start == [.start(id, number: "10086", name: "10086", outgoing: true)])
        #expect(system.update(connecting).isEmpty)
        #expect(system.update(.ended("通话结束")) == [.end(id, reason: .unanswered)])
        #expect(system.update(.ended("通话结束")).isEmpty)
        let retry = try startID(system.update(connecting))
        #expect(retry != id)
        #expect(system.update(.idle) == [.end(retry, reason: .unanswered)])
    }

    @Test func hangupWhileWaitingForStart() async throws {
        let server = StubServer()
        defer { server.close() }
        let center = CallCenter(api: server.api, audio: SilentAudio(), rules: { nil })
        let system = center.systemCalls
        // A hangup while permission / CallKit is pending must cancel the dial.
        // Supply both replies so an accidental pair of requests can't hit the network.
        server.reply()
        server.reply()
        let dial = try #require(center.beginDial("10086", cardID: "sim") {
            await center.hangup()
        })
        let id = try startID(system.update(center.phase))
        await dial.value
        #expect(server.requests.isEmpty)
        #expect(center.phase == .ended("通话结束"))
        #expect(system.update(center.phase) == [.end(id, reason: .local)])
    }

    @Test func takenByAI() throws {
        let system = SystemCalls()
        let ai = try card("active", assistant: true)
        let call = ai.calls[0]
        let ringing = try card("incoming")
        #expect(system.update(.ringing(cardID: "sim", call: ringing.calls[0], aiAt: nil, silent: false)).isEmpty)
        let id = try startID(system.update(.connecting(cardID: "sim", number: call.number)))
        let assistant = CallCenter.Phase.assistant(cardID: "sim", call: call, ai: ai.assistant)
        #expect(system.update(assistant) == [.end(id, reason: .elsewhere)])
        #expect(system.update(assistant).isEmpty)
        let takeover = system.update(.active(cardID: "sim", call: call))
        let next = try startID(takeover)
        #expect(next != id)
        #expect(takeover == [.start(next, number: "13800001001", name: "张师傅", outgoing: false),
                             .connected(next)])
    }

    @Test func onlyOnce() throws {
        let system = SystemCalls()
        let call = try card("active").calls[0]
        let active = CallCenter.Phase.active(cardID: "sim", call: call)
        let web = CallCenter.Phase.elsewhere(cardID: "sim", call: call)
        #expect(system.update(web).isEmpty)
        let commands = (0..<3).flatMap { _ in system.update(active) }
        let id = try startID(commands)
        #expect(commands == [.start(id, number: "13800001001", name: "张师傅", outgoing: false),
                             .connected(id)])
        #expect(system.update(web) == [.end(id, reason: .elsewhere)])
        #expect(system.update(.idle).isEmpty)
    }

    @Test func intentNumbers() {
        #expect(dialNumber(from: "+86 138-0000-1001") == "+8613800001001")
        #expect(dialNumber(from: "10086") == "10086")
        #expect(dialNumber(from: "邮箱@x") == nil)
        #expect(dialNumber(from: "+1 (212) 555-0100") == "+12125550100")
        #expect(dialNumber(from: "+86") == nil)
        #expect(dialNumber(from: "+86+10086") == nil)
        #expect(dialNumber(from: "10086;1") == nil)
    }
}
