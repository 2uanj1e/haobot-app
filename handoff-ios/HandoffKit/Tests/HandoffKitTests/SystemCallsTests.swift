import Foundation
@testable import HandoffKit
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
        let loud = CallRules(rules: [], quiet: .init(enabled: false, from: "23:00", to: "07:00"), decline: "assistant")
        let center = CallCenter(api: server.api, audio: SilentAudio(), rules: { loud })
        let system = center.systemCalls
        center.update([try card("incoming")])
        let id = systemCallID(cardID: "sim", recordID: 25)
        #expect(system.update(center.phase) == [.incoming(id, number: "13800001001", name: "张师傅")])
        #expect(system.requestAnswer() == [.answer(id)])
        #expect(system.systemAnswered(id))
        server.reply()
        let answer = try #require(center.beginAnswer())
        #expect(system.update(center.phase).isEmpty)
        await answer.value
        center.update([try card("active")])
        #expect(system.update(center.phase).isEmpty)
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
        let id = systemCallID(cardID: "sim", recordID: 25)
        #expect(system.update(.ringing(cardID: "sim", call: ringing.calls[0], aiAt: nil, silent: false))
                == [.incoming(id, number: "13800001001", name: "张师傅")])
        let assistant = CallCenter.Phase.assistant(cardID: "sim", call: call, ai: ai.assistant)
        #expect(system.update(assistant) == [.end(id, reason: .elsewhere)])
        #expect(system.update(assistant).isEmpty)
        // A late snapshot of the ringing call must not ring the phone again.
        #expect(system.update(.ringing(cardID: "sim", call: ringing.calls[0], aiAt: nil, silent: false)).isEmpty)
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

@MainActor struct IncomingSystemCallsTests {
    private static let start = Date(timeIntervalSince1970: 1_797_732_000)

    private func live(record: Int = 42, state: String = "incoming", name: String = "张师傅",
                      startedAt: Date = start, texts: [String] = []) throws -> LiveCall {
        let card: Card = try API.decode(Data("""
        {"id":"c1","calls":[{"id":1,"recordId":\(record),"state":"\(state)","incoming":true,"name":"\(name)",
         "number":"13800001001","startedAt":"\(startedAt.formatted(.iso8601))",
         "flash":[\(texts.map { "{\"text\":\"\($0)\"}" }.joined(separator: ","))]}]}
        """.utf8))
        return card.calls[0]
    }

    private func ringing(record: Int = 42, aiAt: Date? = nil, silent: Bool = false,
                         name: String = "张师傅") throws -> CallCenter.Phase {
        .ringing(cardID: "c1", call: try live(record: record, name: name), aiAt: aiAt, silent: silent)
    }

    private func push(record: Int = 42, name: String = "张师傅", until: Date = start.addingTimeInterval(20),
                      text: String? = nil) throws -> PushedCall {
        let extra = try text.map { ",\"text\":" + String(decoding: try JSONEncoder().encode($0), as: UTF8.self) } ?? ""
        let json = """
        {"v":1,"t":"ring","card":"c1","cardName":"主号","record":\(record),"number":"13800001001","name":"\(name)",
         "startedAt":"\(Self.start.formatted(.iso8601))","until":"\(until.formatted(.iso8601))","sound":""\(extra)}
        """
        return .call(try JSONDecoder().decode(IncomingPush.self, from: Data(json.utf8)))
    }

    private let id = systemCallID(cardID: "c1", recordID: 42)
    private var reported: [SystemCallCommand] { [.incoming(id, number: "13800001001", name: "张师傅")] }

    private func incomingID(_ commands: [SystemCallCommand]) throws -> UUID {
        guard case let .incoming(id, _, _, _) = commands.first else { throw Missing() }
        return id
    }
    private struct Missing: Error {}

    @Test func callIDs() {
        #expect(systemCallID(cardID: "c1", recordID: 42) == systemCallID(cardID: "c1", recordID: 42))
        #expect(systemCallID(cardID: "c1", recordID: 42) != systemCallID(cardID: "c1", recordID: 43))
        #expect(systemCallID(cardID: "c1", recordID: 42) != systemCallID(cardID: "c2", recordID: 42))
        let bytes = systemCallID(cardID: "c1", recordID: 42).uuid
        #expect(bytes.6 >> 4 == 5)
        #expect(bytes.8 >> 6 == 0b10)
    }

    @Test func ringingReportsIncoming() throws {
        let system = SystemCalls()
        #expect(system.update(try ringing()) == reported)
        #expect(system.update(try ringing()).isEmpty)
        #expect(system.ringingCall?.cardID == "c1")
        #expect(system.ringingCall?.recordID == 42)
        #expect(!system.needsAppRinger)
        // A caller without a name is shown by number.
        let other = SystemCalls()
        let commands = other.update(try ringing(name: "  "))
        #expect(commands == [.incoming(id, number: "13800001001", name: phoneText("13800001001"))])
    }

    /// The text that came with a call goes to the system with it, and again only when it changed.
    @Test func textWithCall() throws {
        let long = String(repeating: "快递 ", count: 100)
        func incoming(_ text: String?) -> [SystemCallCommand] { [.incoming(id, number: "13800001001", name: "张师傅", text: text)] }
        func update(_ text: String?) -> [SystemCallCommand] { [.update(id, number: "13800001001", name: "张师傅", text: text)] }
        func ringing(_ texts: String...) throws -> CallCenter.Phase {
            .ringing(cardID: "c1", call: try live(texts: texts), aiAt: nil, silent: false)
        }

        let pushed = SystemCalls()
        #expect(pushed.pushed(try push(text: "到楼下了"), now: Self.start) == incoming("到楼下了"))
        #expect(pushed.update(try ringing("到楼下了")).isEmpty)
        #expect(pushed.update(try ringing()).isEmpty)
        #expect(pushed.update(try ringing("到楼下了", "请接一下")) == update("到楼下了 请接一下"))
        #expect(pushed.systemAnswered(id))
        #expect(pushed.update(.active(cardID: "c1", call: try live(state: "active", texts: ["到楼下了", "请接一下", "第三条"]))).isEmpty)

        // The push has less of a long one than the status.
        let cut = SystemCalls()
        guard case let .incoming(_, _, _, text) = cut.pushed(try push(text: String(long.prefix(200)) + "…"), now: Self.start).first else {
            throw Missing()
        }
        #expect(text?.count == 81)
        #expect(cut.update(try ringing(long)).isEmpty)

        let late = SystemCalls()
        #expect(late.update(try self.ringing()) == reported)
        #expect(late.pushed(try push(text: "\n "), now: Self.start).isEmpty)
        #expect(late.update(try ringing("请接一下")) == update("请接一下"))
        #expect(late.systemDeclined(id))
        #expect(late.update(try ringing("请接一下", "再打来")).isEmpty)
    }

    /// The system's screen shows on a locked phone: never with a code.
    @Test func codeHiddenOnCallScreen() throws {
        let card: Card = try API.decode(Data("""
        {"id":"c1","calls":[{"id":1,"recordId":42,"state":"incoming","incoming":true,"number":"13800001001","name":"张师傅",
         "flash":[{"text":"验证码 384921，稍后来电","code":"384921","from":"10690000"}]}]}
        """.utf8))
        let system = SystemCalls()
        _ = system.pushed(try push(text: "验证码 ••••••，稍后来电"), now: Self.start)
        #expect(system.update(.ringing(cardID: "c1", call: card.calls[0], aiAt: nil, silent: false)).isEmpty)
        #expect(SystemCalls().update(.ringing(cardID: "c1", call: card.calls[0], aiAt: nil, silent: false)) ==
                [.incoming(id, number: "13800001001", name: "张师傅", text: "验证码 ••••••，稍后来电")])
    }

    @Test func callerNameWithText() {
        #expect(systemCallerName("张师傅", text: nil) == "张师傅")
        #expect(systemCallerName("张师傅", text: "到楼下了") == "张师傅 · 短信：到楼下了")
        #expect(callScreenText(" 一\n\n二  三 ") == "一 二 三")
        #expect(callScreenText(" \n") == nil)
        #expect(callScreenText(nil) == nil)
        #expect(callScreenText(String(repeating: "字", count: 80))?.count == 80)
    }

    @Test func noticeAlreadyOnCallPage() throws {
        let call = try live(texts: ["快递到楼下了"])
        #expect(call.shows("快递到楼下了"))
        #expect(call.shows("快递到楼下了\n（短信不完整，部分分段没有收到）"))
        #expect(!call.shows("快递到楼下了，请下来取"))
        #expect(!call.shows("别的短信"))
        #expect(!(try live()).shows("快递到楼下了"))
    }

    @Test func silentNotReported() throws {
        let system = SystemCalls()
        #expect(system.update(try ringing(silent: true)).isEmpty)
        #expect(system.ringingCall == nil)
        #expect(!system.needsAppRinger)
    }

    @Test func pushThenStatus() throws {
        let system = SystemCalls()
        #expect(system.pushed(try push(), now: Self.start) == reported)
        #expect(system.update(try ringing()).isEmpty)
        #expect(system.pushed(try push(), now: Self.start).isEmpty)
    }

    @Test func statusThenPush() throws {
        let system = SystemCalls()
        #expect(system.update(try ringing()) == reported)
        #expect(system.pushed(try push(), now: Self.start).isEmpty)
        #expect(system.currentID == id)
    }

    @Test func answeredFromSystem() throws {
        let system = SystemCalls()
        _ = system.update(try ringing())
        #expect(!system.systemAnswered(UUID()))
        #expect(system.systemAnswered(id))
        #expect(!system.systemAnswered(id))
        #expect(system.ringingCall == nil)
        #expect(system.update(.connecting(cardID: "c1", number: "13800001001")).isEmpty)
        #expect(system.update(.active(cardID: "c1", call: try live(state: "active"))).isEmpty)
        #expect(system.update(.ended("通话结束")) == [.end(id, reason: .remote)])
        #expect(system.update(.idle).isEmpty)
    }

    @Test func answerInApp() throws {
        let system = SystemCalls()
        _ = system.update(try ringing())
        #expect(system.requestAnswer() == [.answer(id)])

        let refused = SystemCalls()
        _ = refused.update(try ringing())
        refused.reportFailed(id)
        #expect(refused.requestAnswer().isEmpty)
        #expect(refused.needsAppRinger)
        // Later snapshots of the same call are not reported again.
        #expect(refused.update(try ringing()).isEmpty)
        #expect(refused.needsAppRinger)
        let start = refused.update(.connecting(cardID: "c1", number: "13800001001"))
        guard case let .start(next, number, name, outgoing) = start.first, start.count == 1 else {
            Issue.record("expected a start, got \(start)")
            return
        }
        #expect(next != id)
        #expect(number == "13800001001" && name == "张师傅" && !outgoing)
        #expect(!refused.needsAppRinger)
    }

    @Test func callerHungUp() throws {
        let system = SystemCalls()
        _ = system.update(try ringing())
        #expect(system.update(.ended("对方挂断了")) == [.end(id, reason: .unanswered)])
        #expect(system.update(.idle).isEmpty)
    }

    @Test func declinedFromSystem() throws {
        let system = SystemCalls()
        _ = system.update(try ringing())
        #expect(!system.systemDeclined(UUID()))
        #expect(system.systemDeclined(id))
        #expect(!system.systemDeclined(id))
        #expect(system.requestAnswer().isEmpty)
        // The decline is still on its way to the server.
        #expect(system.update(try ringing()).isEmpty)
        #expect(system.update(.ended("对方挂断了")).isEmpty)

        // Declined, then the AI takes it: nothing more for the system.
        let ai = SystemCalls()
        _ = ai.update(try ringing())
        #expect(ai.systemDeclined(id))
        let card: Card = try API.decode(Data(#"{"id":"c1","calls":[],"assistant":{"active":true,"recordId":42}}"#.utf8))
        #expect(ai.update(.assistant(cardID: "c1", call: try live(state: "active"), ai: card.assistant)).isEmpty)
    }

    // Declined on the lock screen, then answered in the app before the decline reached home.
    @Test func answeredAfterDecline() throws {
        let system = SystemCalls()
        _ = system.update(try ringing())
        #expect(system.systemDeclined(id))
        let start = system.update(.connecting(cardID: "c1", number: "13800001001"))
        guard case let .start(next, _, name, outgoing) = start.first, start.count == 1 else {
            Issue.record("expected a start, got \(start)")
            return
        }
        #expect(next != id && name == "张师傅" && !outgoing)
    }

    // Answered on the system's screen, but home refused the answer.
    @Test func answerFailedAtHome() throws {
        let system = SystemCalls()
        _ = system.pushed(try push(), now: Self.start)
        #expect(system.ringingID == id)
        #expect(system.systemAnswered(id))
        #expect(system.ringingID == nil)
        system.reportFailed(id)
        #expect(system.currentID == nil)
        #expect(system.needsAppRinger)
        #expect(system.update(try ringing()).isEmpty)
        let start = system.update(.connecting(cardID: "c1", number: "13800001001"))
        guard case let .start(next, _, _, outgoing) = start.first, start.count == 1 else {
            Issue.record("expected a start, got \(start)")
            return
        }
        #expect(next != id && !outgoing)
    }

    @Test func declinedBeforeAnswering() throws {
        let system = SystemCalls()
        _ = system.update(try ringing())
        #expect(system.systemAnswered(id))
        #expect(!system.systemDeclined(id))
    }

    @Test func nextCallRingsAgain() throws {
        let system = SystemCalls()
        _ = system.update(try ringing())
        let next = systemCallID(cardID: "c1", recordID: 43)
        #expect(system.update(try ringing(record: 43))
                == [.end(id, reason: .unanswered), .incoming(next, number: "13800001001", name: "张师傅")])
    }

    @Test func pushedButGone() throws {
        let system = SystemCalls()
        _ = system.pushed(try push(), now: Self.start)
        #expect(system.update(.idle) == [.end(id, reason: .unanswered)])
        #expect(system.ringingCall == nil)
    }

    @Test func expires() throws {
        let until = Self.start.addingTimeInterval(20)
        let system = SystemCalls()
        _ = system.pushed(try push(until: until), now: Self.start)
        #expect(system.ringingUntil == until)
        #expect(system.expire(now: until.addingTimeInterval(-1)).isEmpty)
        #expect(system.expire(now: until.addingTimeInterval(1)) == [.end(id, reason: .unanswered)])
        #expect(system.expire(now: until.addingTimeInterval(2)).isEmpty)
        #expect(system.ringingUntil == nil)
        // The call may still show as ringing for a moment; don't ring again.
        #expect(system.update(try ringing()).isEmpty)

        let answered = SystemCalls()
        _ = answered.pushed(try push(until: until), now: Self.start)
        #expect(answered.systemAnswered(id))
        #expect(answered.expire(now: until.addingTimeInterval(1)).isEmpty)
    }

    // The deadline follows the live status: the owner may skip the AI.
    @Test func deadlineFollowsStatus() throws {
        let until = Self.start.addingTimeInterval(20)
        let system = SystemCalls()
        _ = system.pushed(try push(until: until), now: Self.start)
        #expect(system.update(try ringing(aiAt: nil)).isEmpty)
        #expect(system.ringingUntil == Self.start.addingTimeInterval(90))
        #expect(system.expire(now: until.addingTimeInterval(1)).isEmpty)
        let soon = Self.start.addingTimeInterval(10)
        #expect(system.update(try ringing(aiAt: soon)).isEmpty)
        #expect(system.ringingUntil == soon)
    }

    @Test func unreadableAdopted() throws {
        let system = SystemCalls()
        let commands = system.pushed(.unreadable, now: Self.start)
        let u = try incomingID(commands)
        #expect(commands == [.incoming(u, number: "", name: "号码托管来电")])
        #expect(system.ringingCall == nil)
        #expect(system.pushed(.unreadable, now: Self.start).isEmpty)
        #expect(system.update(try ringing()) == [.update(u, number: "13800001001", name: "张师傅")])
        #expect(system.update(try ringing()).isEmpty)
        #expect(system.ringingCall?.recordID == 42)
        #expect(system.pushed(try push(), now: Self.start).isEmpty)
        #expect(system.systemAnswered(u))
    }

    @Test func unreadableThenReadablePush() throws {
        let system = SystemCalls()
        let u = try incomingID(system.pushed(.unreadable, now: Self.start))
        #expect(system.pushed(try push(), now: Self.start) == [.update(u, number: "13800001001", name: "张师傅")])
        #expect(system.ringingUntil == Self.start.addingTimeInterval(20))
    }

    @Test func unreadableExpires() throws {
        let system = SystemCalls()
        let u = try incomingID(system.pushed(.unreadable, now: Self.start))
        #expect(system.expire(now: Self.start.addingTimeInterval(59)).isEmpty)
        #expect(system.expire(now: Self.start.addingTimeInterval(61)) == [.end(u, reason: .unanswered)])
    }

    // Answered or declined on the lock screen before the live status arrived.
    @Test func unreadableAnsweredEarly() throws {
        let system = SystemCalls()
        let u = try incomingID(system.pushed(.unreadable, now: Self.start))
        #expect(system.systemDeclined(u))
        #expect(system.update(try ringing()).isEmpty)
        #expect(system.update(.ended("对方挂断了")).isEmpty)
        #expect(system.update(try ringing(record: 43)) == [.incoming(systemCallID(cardID: "c1", recordID: 43),
                                                                       number: "13800001001", name: "张师傅")])
    }

    // A second incoming call rings as call waiting; a third is reported and ended at once.
    @Test func pushWhileBusy() throws {
        let system = SystemCalls()
        let call = try live(state: "active")
        let active = system.update(.active(cardID: "c1", call: call))
        guard case let .start(current, _, _, _) = active.first else {
            Issue.record("expected a start")
            return
        }
        let second = systemCallID(cardID: "c1", recordID: 43)
        let waitingCmds = system.pushed(try push(record: 43), now: Self.start)
        #expect(waitingCmds == [.incoming(second, number: "13800001001", name: "张师傅")])
        #expect(system.currentID == current)
        #expect(system.ringingID == second)
        // Third incoming push while one is active and one is ringing is reported and ended.
        let commands = system.pushed(try push(record: 44), now: Self.start)
        let extra = try incomingID(commands)
        #expect(extra != current && extra != second)
        #expect(commands == [.incoming(extra, number: "13800001001", name: "张师傅"), .end(extra, reason: .unanswered)])
        #expect(system.pushed(.unreadable, now: Self.start).isEmpty)
    }

    @Test func holdAndAcceptAndSwap() throws {
        let system = SystemCalls()
        let call1 = try live(record: 42, state: "active")
        let call1Held = try live(record: 42, state: "held")
        let call2Ringing = try live(record: 43, state: "waiting", name: "李四")
        let call2Active = try live(record: 43, state: "active", name: "李四")
        let call2Held = try live(record: 43, state: "held", name: "李四")
        let id1 = systemCallID(cardID: "c1", recordID: 42)
        let id2 = systemCallID(cardID: "c1", recordID: 43)

        let started = system.sync(phase: .active(cardID: "c1", call: call1), held: nil, waiting: nil)
        #expect(started.contains { if case .start = $0 { true } else { false } })
        let sys1 = try #require(system.systemID(cardID: "c1", recordID: 42))
        #expect(sys1 != id1) // started call uses generated UUID

        // Second call arrives as waiting
        let waitCmds = system.sync(
            phase: .active(cardID: "c1", call: call1),
            held: nil,
            waiting: CallCenter.WaitingCall(cardID: "c1", call: call2Ringing, aiAt: nil, silent: false)
        )
        #expect(waitCmds == [.incoming(id2, number: "13800001001", name: "李四")])
        #expect(system.ringingID == id2)

        // Hold & Accept
        #expect(system.systemAnswered(id2))
        let holdCmds = system.sync(
            phase: .active(cardID: "c1", call: call2Active),
            held: CallCenter.HeldCall(cardID: "c1", call: call1Held),
            waiting: nil
        )
        #expect(holdCmds == [.setHeld(sys1, onHold: true)])

        // Swap back to call 1: hold ALWAYS precedes unhold.
        let swapCmds = system.sync(
            phase: .active(cardID: "c1", call: call1),
            held: CallCenter.HeldCall(cardID: "c1", call: call2Held),
            waiting: nil
        )
        #expect(swapCmds == [.setHeld(id2, onHold: true), .setHeld(sys1, onHold: false)])

        // Remote hangup of call 1 auto-unholds call 2
        let resumeCmds = system.sync(phase: .active(cardID: "c1", call: call2Active), held: nil, waiting: nil)
        #expect(resumeCmds.contains(.end(sys1, reason: .remote)))
        #expect(resumeCmds.contains(.setHeld(id2, onHold: false)))
    }

    @Test func endAndAcceptAndDeclineWaiting() throws {
        let system = SystemCalls()
        let call1 = try live(record: 42, state: "active")
        let call2Ringing = try live(record: 43, state: "waiting", name: "李四")
        let call2Active = try live(record: 43, state: "active", name: "李四")
        let id2 = systemCallID(cardID: "c1", recordID: 43)

        _ = system.sync(phase: .active(cardID: "c1", call: call1), held: nil, waiting: nil)
        let sys1 = try #require(system.systemID(cardID: "c1", recordID: 42))
        _ = system.sync(
            phase: .active(cardID: "c1", call: call1),
            held: nil,
            waiting: CallCenter.WaitingCall(cardID: "c1", call: call2Ringing, aiAt: nil, silent: false)
        )

        // Decline waiting leaves active call intact
        let declineCmds = system.sync(phase: .active(cardID: "c1", call: call1), held: nil, waiting: nil)
        #expect(declineCmds == [.end(id2, reason: .unanswered)])

        // Another waiting call arrives, then End & Accept
        let call3Ringing = try live(record: 44, state: "waiting", name: "王五")
        let id3 = systemCallID(cardID: "c1", recordID: 44)
        _ = system.sync(
            phase: .active(cardID: "c1", call: call1),
            held: nil,
            waiting: CallCenter.WaitingCall(cardID: "c1", call: call3Ringing, aiAt: nil, silent: false)
        )
        #expect(system.systemAnswered(id3))
        let endAcceptCmds = system.sync(phase: .active(cardID: "c1", call: call2Active), held: nil, waiting: nil)
        #expect(endAcceptCmds.contains(.end(sys1, reason: .remote)))
        #expect(system.systemID(cardID: "c1", recordID: 43) != nil)
    }

    @Test func loneHoldAndResume() throws {
        let system = SystemCalls()
        let active = try live(record: 42, state: "active")
        let held = try live(record: 42, state: "held")
        _ = system.sync(phase: .active(cardID: "c1", call: active), held: nil, waiting: nil)
        let sys1 = try #require(system.systemID(cardID: "c1", recordID: 42))
        #expect(system.sync(phase: .active(cardID: "c1", call: held), held: nil, waiting: nil)
                == [.setHeld(sys1, onHold: true)])
        #expect(system.sync(phase: .active(cardID: "c1", call: active), held: nil, waiting: nil)
                == [.setHeld(sys1, onHold: false)])
    }

    @Test func holdAndAcceptConnectingKeepsBothCalls() throws {
        let system = SystemCalls()
        let call1Ringing = try live(record: 42, state: "incoming")
        let call1Active = try live(record: 42, state: "active")
        let call2Waiting = try live(record: 43, state: "waiting", name: "李四")
        let id1 = systemCallID(cardID: "c1", recordID: 42)
        let id2 = systemCallID(cardID: "c1", recordID: 43)

        // Incoming Call 1 answered and connected
        _ = system.sync(phase: .ringing(cardID: "c1", call: call1Ringing, aiAt: nil, silent: false), held: nil, waiting: nil)
        #expect(system.systemAnswered(id1))
        _ = system.sync(phase: .active(cardID: "c1", call: call1Active), held: nil, waiting: nil)

        // Waiting Call 2 arrives and is answered on the system screen
        let waitCmds = system.sync(
            phase: .active(cardID: "c1", call: call1Active),
            held: nil,
            waiting: CallCenter.WaitingCall(cardID: "c1", call: call2Waiting, aiAt: nil, silent: false)
        )
        #expect(waitCmds == [.incoming(id2, number: "13800001001", name: "李四")])
        #expect(system.systemAnswered(id2))

        // While Call 2 is .connecting, Call 1 is still "active" in heldCall: keep both, emit no .end or premature .setHeld.
        let connectingCmds = system.sync(
            phase: .connecting(cardID: "c1", number: "13800001001"),
            held: CallCenter.HeldCall(cardID: "c1", call: call1Active),
            waiting: nil
        )
        #expect(connectingCmds.isEmpty)
        #expect(system.systemID(cardID: "c1", recordID: 42) == id1)
        #expect(system.systemID(cardID: "c1", recordID: 43) == id2)
    }

    @Test func switchingSuppressesHoldSync() throws {
        let system = SystemCalls()
        let call1 = try live(record: 42, state: "active")
        let call1Held = try live(record: 42, state: "held")
        let call2 = try live(record: 43, state: "active", name: "李四")
        let call2Held = try live(record: 43, state: "held", name: "李四")

        _ = system.sync(phase: .active(cardID: "c1", call: call1), held: nil, waiting: nil)
        let sys1 = try #require(system.systemID(cardID: "c1", recordID: 42))
        _ = system.sync(phase: .active(cardID: "c1", call: call2),
                        held: CallCenter.HeldCall(cardID: "c1", call: call1Held), waiting: nil)
        let sys2 = try #require(system.systemID(cardID: "c1", recordID: 43))

        // While switching is in flight, intermediate snapshots must not emit .setHeld.
        let suppressed = system.sync(phase: .active(cardID: "c1", call: call1),
                                     held: CallCenter.HeldCall(cardID: "c1", call: call2Held),
                                     waiting: nil, switching: true)
        #expect(suppressed.isEmpty)

        // Once switching completes, hold precedes unhold.
        let settled = system.sync(phase: .active(cardID: "c1", call: call1),
                                  held: CallCenter.HeldCall(cardID: "c1", call: call2Held),
                                  waiting: nil, switching: false)
        #expect(settled == [.setHeld(sys2, onHold: true), .setHeld(sys1, onHold: false)])
    }

    // Suspended right after a decline on the lock screen, the app never heard
    // how that call ended. The next call's push must still ring.
    @Test func pushAfterDeclineUnheard() throws {
        let system = SystemCalls()
        _ = system.pushed(try push(), now: Self.start)
        #expect(system.systemDeclined(id))
        let next = systemCallID(cardID: "c1", recordID: 43)
        #expect(system.pushed(try push(record: 43), now: Self.start.addingTimeInterval(80))
                == [.incoming(next, number: "13800001001", name: "张师傅")])
        #expect(system.ringingID == next)
        // The new call, pushed again, rings only once.
        let again = system.pushed(try push(record: 43), now: Self.start.addingTimeInterval(81))
        #expect(again.isEmpty)
    }

    // Suspended through the expiry of an unanswered call.
    @Test func pushAfterExpiryUnheard() throws {
        let until = Self.start.addingTimeInterval(20)
        let system = SystemCalls()
        _ = system.pushed(try push(until: until), now: Self.start)
        let next = systemCallID(cardID: "c1", recordID: 43)
        #expect(system.pushed(try push(record: 43, until: until.addingTimeInterval(80)), now: until.addingTimeInterval(60))
                == [.end(id, reason: .unanswered), .incoming(next, number: "13800001001", name: "张师傅")])
        #expect(system.ringingID == next)
        // A call still ringing in time keeps the system busy.
        let other = try push(record: 44, until: until.addingTimeInterval(80))
        let busy = system.pushed(other, now: until.addingTimeInterval(61))
        let extra = try incomingID(busy)
        #expect(busy == [.incoming(extra, number: "13800001001", name: "张师傅"), .end(extra, reason: .unanswered)])
        #expect(system.ringingID == next)
    }

    // Every push must report a call inside its PushKit callback. Commands
    // that report none leave the bridge to report the matched call again.
    @Test func pushReportsACall() throws {
        let system = SystemCalls()
        #expect(system.pushed(.unreadable, now: Self.start).reportsCall)
        // Naming the unreadable call is only an update: reported again.
        #expect(!system.pushed(try push(), now: Self.start).reportsCall)
        #expect(!system.pushed(try push(), now: Self.start).reportsCall)
        // Busy with it: another call is reported and ended.
        #expect(system.pushed(try push(record: 43), now: Self.start).reportsCall)
    }

    // An unreadable push lets go of a call the app slept through, too.
    @Test func unreadablePushAfterDeclineUnheard() throws {
        let system = SystemCalls()
        _ = system.pushed(try push(), now: Self.start)
        #expect(system.systemDeclined(id))
        let commands = system.pushed(.unreadable, now: Self.start.addingTimeInterval(80))
        let next = try incomingID(commands)
        #expect(commands == [.incoming(next, number: "", name: SystemCalls.unreadableName)])
        #expect(system.ringingID == next)
    }

    @Test func unreadablePushAfterExpiryUnheard() throws {
        let until = Self.start.addingTimeInterval(20)
        let system = SystemCalls()
        _ = system.pushed(try push(until: until), now: Self.start)
        let commands = system.pushed(.unreadable, now: until.addingTimeInterval(60))
        let next = try incomingID(Array(commands.dropFirst()))
        #expect(commands == [.end(id, reason: .unanswered), .incoming(next, number: "", name: SystemCalls.unreadableName)])
        #expect(system.ringingID == next)
        // A call still ringing in time keeps the system busy.
        #expect(system.pushed(.unreadable, now: until.addingTimeInterval(61)).isEmpty)
        #expect(system.ringingID == next)
    }

    @Test func pushAfterTheCallEnded() throws {
        let system = SystemCalls()
        _ = system.update(try ringing())
        #expect(system.systemDeclined(id))
        _ = system.update(.ended("对方挂断了"))
        let commands = system.pushed(try push(), now: Self.start)
        let extra = try incomingID(commands)
        #expect(extra != id)
        #expect(commands == [.incoming(extra, number: "13800001001", name: "张师傅"), .end(extra, reason: .unanswered)])
    }

    @Test func holdPrecedesStartWhenActiveCallIsReplaced() throws {
        let system = SystemCalls()
        let call1Active = try live(record: 42, state: "active")
        let call1Held = try live(record: 42, state: "held")
        let call2Active = try live(record: 43, state: "active", name: "李四")

        _ = system.sync(phase: .active(cardID: "c1", call: call1Active), held: nil, waiting: nil)
        let sys1 = try #require(system.systemID(cardID: "c1", recordID: 42))

        // Call 2 appears active while Call 1 simultaneously transitions to held.
        let cmds = system.sync(
            phase: .active(cardID: "c1", call: call2Active),
            held: CallCenter.HeldCall(cardID: "c1", call: call1Held),
            waiting: nil
        )
        let holdIdx = try #require(cmds.firstIndex { $0 == .setHeld(sys1, onHold: true) })
        let startIdx = try #require(cmds.firstIndex { if case .start = $0 { true } else { false } })
        #expect(holdIdx < startIdx)
    }

    @Test func heldCallNeverStartsWhileAnotherCallActive() throws {
        let system = SystemCalls()
        let call1Held = try live(record: 42, state: "held")
        let call2Active = try live(record: 43, state: "active", name: "李四")

        // Call 1 is missing from SystemCalls while Call 2 is active: only Call 2 may start.
        let cmds = system.sync(
            phase: .active(cardID: "c1", call: call2Active),
            held: CallCenter.HeldCall(cardID: "c1", call: call1Held),
            waiting: nil
        )
        let starts = cmds.filter { if case .start = $0 { true } else { false } }
        #expect(starts.count == 1)
        #expect(system.systemID(cardID: "c1", recordID: 43) != nil)
        #expect(system.systemID(cardID: "c1", recordID: 42) == nil)
    }

    @Test func loneHeldCallStartsBeforeHold() throws {
        let system = SystemCalls()
        let call1Held = try live(record: 42, state: "held")

        let cmds = system.sync(phase: .active(cardID: "c1", call: call1Held), held: nil, waiting: nil)
        let sys1 = try #require(system.systemID(cardID: "c1", recordID: 42))
        #expect(system.contains(sys1))
        let startIdx = try #require(cmds.firstIndex { if case .start(sys1, _, _, _) = $0 { true } else { false } })
        let holdIdx = try #require(cmds.firstIndex { $0 == .setHeld(sys1, onHold: true) })
        #expect(startIdx < holdIdx)
    }

    @Test func containsTracksUUIDs() throws {
        let system = SystemCalls()
        let id = systemCallID(cardID: "c1", recordID: 42)
        #expect(!system.contains(id))
        _ = system.update(try ringing())
        #expect(system.contains(id))
        #expect(!system.contains(UUID()))
        _ = system.update(.idle)
        #expect(!system.contains(id))
    }

    @Test func refusedWaitingCallStartsFreshInConnectingWhileCall1Active() throws {
        let system = SystemCalls()
        let call1Active = try live(record: 42, state: "active")
        let call2Waiting = try live(record: 43, state: "waiting", name: "老王")
        let id2 = systemCallID(cardID: "c1", recordID: 43)

        _ = system.sync(phase: .active(cardID: "c1", call: call1Active), held: nil, waiting: nil)
        let sys1 = try #require(system.systemID(cardID: "c1", recordID: 42))

        _ = system.sync(
            phase: .active(cardID: "c1", call: call1Active),
            held: nil,
            waiting: CallCenter.WaitingCall(cardID: "c1", call: call2Waiting, aiAt: nil, silent: false)
        )
        // CallKit refuses Call 2 (e.g. Simulator or DND on device)
        system.reportFailed(id2)

        let cmds = system.sync(
            phase: .connecting(cardID: "c1", number: "13900000004"),
            held: CallCenter.HeldCall(cardID: "c1", call: call1Active),
            waiting: nil
        )
        let holdIdx = try #require(cmds.firstIndex { $0 == .setHeld(sys1, onHold: true) })
        let startIdx = try #require(cmds.firstIndex {
            if case let .start(id, _, _, _) = $0 { id != sys1 } else { false }
        })
        #expect(holdIdx < startIdx)
        #expect(system.systemID(cardID: "c1", recordID: 42) == sys1)
    }

    @Test func decliningTheSecondCallKeepsTheDialedOne() throws {
        let system = SystemCalls()
        let dialing = CallCenter.Phase.connecting(cardID: "c1", number: "10086")
        let waiting = CallCenter.WaitingCall(cardID: "c1", call: try live(record: 43, state: "waiting", name: "李四"), aiAt: nil, silent: false)
        _ = system.sync(phase: dialing, held: nil, waiting: nil)
        let out = try #require(system.currentID)
        #expect(system.connectingID == out)
        #expect(system.sync(phase: dialing, held: nil, waiting: waiting).count == 1)
        #expect(system.systemDeclined(systemCallID(cardID: "c1", recordID: 43)))
        #expect(system.sync(phase: dialing, held: nil, waiting: waiting).isEmpty)
        #expect(system.contains(out))
    }

    @Test func ringingIDOfAnotherCall() throws {
        let system = SystemCalls()
        let waiting = CallCenter.WaitingCall(cardID: "c2", call: try live(record: 43, state: "incoming", name: "李四"), aiAt: nil, silent: false)
        _ = system.sync(phase: try ringing(record: 42, silent: true), held: nil, waiting: waiting)
        #expect(system.ringingID(cardID: "c1", recordID: 42) == nil)
        #expect(system.ringingID(cardID: "c2", recordID: 43) == systemCallID(cardID: "c2", recordID: 43))
        let unread = SystemCalls()
        _ = unread.pushed(.unreadable, now: .now)
        #expect(unread.ringingID(cardID: "c1", recordID: 42) == unread.ringingID)
        #expect(unread.ringingID != nil)
    }
}
