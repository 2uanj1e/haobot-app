import XCTest

nonisolated final class CallWalk: WalkCase {
    var variant: String { environment("CALL_VARIANT") }
    var single: Bool { variant == "single-light" }
    var modemName: String { single ? "sim0" : "sim1" }

    @MainActor override func prepare() throws {
        guard environment("WALK_PART") == "calls",
              ["single-light", "dual-light", "dual-dark", "dual-large"].contains(variant) else {
            throw WalkIssue("This test requires the calls walk and its simulated gateway.")
        }
        try super.prepare()
        app.launchEnvironment["HANDOFF_CALL_WALK"] = "1"
        if variant == "dual-large" { useLargestText() }
        // A still-ringing call can cover Home before connected() finds the
        // fixture. Clean up through the original host before launching.
        try control("call-reset")
        try connected()
        try control("call-ready")
    }

    @MainActor override func finish() throws {
        if testRun?.failureCount != 0 {
            try? shot("failure-calls")
            try? modem("hangup", card: modemName)
        }
        try super.finish()
    }
}

@MainActor extension CallWalk {
    private func checkCard(_ name: String, in content: XCUIElement) throws {
        guard single else {
            let card = try see(app.staticTexts["call.card"].firstMatch, "the selected card")
            XCTAssertEqual(card.label, name)
            return
        }

        // Home remains in the accessibility tree behind the cover. Card names
        // and the dial picker live in the foreground screen's scroll view.
        guard content.waitForExistence(timeout: 2) else { throw WalkIssue("Missing call screen content.") }
        let screen = try content.snapshot()
        guard !screen.children.isEmpty else { throw WalkIssue("Empty call screen content.") }
        let forbidden = ["主号", "副号", "两张卡", "所有的卡", "SIM 卡"]
        func check(_ node: any XCUIElementSnapshot) throws {
            if node.identifier == "call.card" || node.identifier == "dial.card" {
                throw WalkIssue("Unexpected \(node.identifier) on a single-card call screen.")
            }
            for text in [node.label, node.value as? String ?? ""] {
                if let label = forbidden.first(where: { text.contains($0) }) {
                    throw WalkIssue("Unexpected 「\(label)」 on a single-card call screen.")
                }
            }
            for child in node.children { try check(child) }
        }
        try check(screen)
    }

    private func revealIncomingAction(_ title: String) throws {
        let action = button(title)
        let rowTop = min(try frame(of: button("接听"), named: "answer").minY,
                         try frame(of: button("拒接"), named: "decline").minY)
        let details = app.scrollViews["incoming.details"].firstMatch
        for _ in 0..<4 {
            if let rect = action.current?.frame, rect.maxY <= rowTop, visible(action) { return }
            try see(details, "the scrollable caller details")
            details.swipeUp()
        }
        throw WalkIssue("The incoming action \(title) is covered by the bottom row.")
    }

    private func incoming() throws {
        try modem("call", card: modemName, ["from": "13900000003"])
        try see(button("接听"), "incoming call", seconds: 12)
        try see(label("张师傅"), "caller name")
        try checkCard("打到 副号", in: app.scrollViews["incoming.details"].firstMatch)
    }

    private func activeCall() throws {
        let duration = app.staticTexts["call.duration"].firstMatch
        try see(duration, "call duration", seconds: 22)
        let initial = duration.label
        XCTAssertNotNil(initial.range(of: "^[0-9]+:[0-9]{2}$", options: .regularExpression))
        try wait("The in-call timer did not advance.") {
            guard let current = duration.current else { return false }
            return current.label > initial
        }
        try control("call-connected")
        try checkCard("副号", in: app.scrollViews.containing(.staticText, identifier: "call.duration").firstMatch)
    }

    // Answering shows 正在接通… and swaps it for the timer as soon as the line
    // connects, which can land between two separate XCUI queries: the vanished
    // text then costs seconds of XCTest retries or a hittability failure. Read
    // both from one snapshot. activeCall() later checks the timer is hittable.
    private func presentsCall() -> Bool {
        guard let screen = try? app.snapshot() else { return false }
        func found(_ node: any XCUIElementSnapshot) -> Bool {
            if ["call.connecting", "call.duration"].contains(node.identifier),
               !node.frame.isEmpty, node.frame.intersects(screen.frame) { return true }
            return node.children.contains(where: found)
        }
        return found(screen)
    }

    // A call that ends goes straight to 通话结束. Its audio closes a moment
    // before the status changes, which must not flash an audio problem.
    private func endsQuietly(_ what: String) throws {
        let ended = app.staticTexts["通话结束"].firstMatch
        let problems = ["网络不好，正在重连声音…", "通话已变化，请确认当前通话", "声音断了，电话还没挂"]
        let problem = app.staticTexts.matching(NSPredicate(format: "label IN %@", problems)).firstMatch
        let deadline = Date.now.addingTimeInterval(10)
        while !ended.exists {
            if problem.exists { throw WalkIssue("「\(problem.label)」 flashed during \(what).") }
            guard Date.now < deadline else { throw WalkIssue("Missing 通话结束 after \(what).") }
        }
    }

    func test01AnswerAndSendKey() throws {
        try prepare()
        try incoming()
        try shot("incoming-" + variant)
        try revealIncomingAction("让 AI 现在接")
        try revealIncomingAction("这次不用 AI")
        if variant == "dual-large" { try shot("incoming-actions-" + variant) }
        try tap("这次不用 AI")
        try wait("The AI countdown did not disappear.") { !label("AI 将在").exists && !button("这次不用 AI").exists }
        try tap("接听")
        try wait("Answer did not present the call immediately.", seconds: 2) { presentsCall() }
        try activeCall()
        try shot("in-call-" + variant)
        try openRow(button("静音"), "mute")
        try wait("Mute did not engage.") { button("静音").isSelected }
        try tap("静音")
        try tap("免提")
        try wait("Speaker could not be selected.") { button("免提").isSelected }
        try tap("免提")
        try wait("Speaker did not disengage.") { !button("免提").isSelected }
        try tap("收起")
        try tap(row("通话中 "), "return to the call")
        try openRow(button("拨号键盘"), "in-call keypad")
        try openRow(button("key.1"), "DTMF 1")
        try control("call-dtmf")
        try modem("hangup", card: modemName)
        try endsQuietly("remote hangup")
    }

    func test02DeclineToAssistant() throws {
        try prepare()
        try incoming()
        try tap("拒接")
        try control("call-declined")
        try see(row("AI 正在替你接", "张师傅"), "assistant after declining")
        try modem("hangup", card: modemName)
        try wait("Assistant banner remained after hangup.") { !row("AI 正在替你接").exists }
    }

    private func selectSecondary() throws {
        let picker = try see(button("dial.card"), "the card picker")
        func selected() -> Bool {
            guard let current = picker.current else { return false }
            return current.label.contains("副号") || (current.value as? String)?.contains("副号") == true
        }
        // Last-used card persists across appearance rounds. The menu trigger
        // and the checked menu item can both have the label 副号.
        if !selected() {
            picker.tap()
            let option = app.buttons.matching(NSPredicate(format: "identifier != %@ AND label == %@", "dial.card", "副号"))
            try tap(option.firstMatch, "select the second card")
        }
        try wait("The dial pad did not select the second card.") { selected() && visible(picker) }
    }

    func test03DialAndHangUp() throws {
        try prepare()
        try tab("通话")
        try tap("拨号盘")
        try see(button("key.1"), "dial pad")
        if !single {
            try selectSecondary()
        } else {
            try checkCard("副号", in: app.scrollViews.containing(.button, identifier: "key.1").firstMatch)
        }
        try tap("key.1")
        try openRow(button("删除"), "delete a digit")
        for digit in "13900000000" {
            try openRow(button("key." + String(digit)), "on-screen digit")
        }
        try reveal(label("139 0000 0000"), "the formatted destination", up: false)
        try shot("dial-" + variant)
        try control("call-ready")
        try openRow(button("拨号"), "dial the simulator")
        let status = try see(app.staticTexts["call.connecting"].firstMatch, "outgoing call waiting for answer", seconds: 2)
        XCTAssertEqual(status.label, "正在接通…")
        try shot("connecting-" + variant)
        try control("call-dialing")
        try modem("answer", card: modemName)
        try activeCall()
        try openRow(button("挂断"), "end outgoing call")
        try endsQuietly("local hangup")
        try tap("拨号盘")
        let number = app.staticTexts["dial.number"].firstMatch
        try wait("The dial pad should start empty.") { number.current?.label == "输入号码" }
        try tap("拨号")
        try wait("The first tap should only recall the last outgoing number.") {
            number.current?.label == "139 0000 0000" && button("拨号").isEnabled
        }
    }

    private func automaticAssistant(_ number: String, hidden: Bool = false) throws {
        try prepare()
        try control("call-automatic")
        try modem("call", card: modemName, ["from": number])
        try see(button("接听"), "ring before automatic pickup", seconds: 8)
        if hidden {
            try tap("incoming.hide")
            try see(button("incoming.banner"), "ringing banner before automatic pickup")
        }
        let banner = row("AI 正在替你接")
        try see(banner, "automatic pickup", seconds: 20)
        XCTAssertFalse(button("incoming.banner").exists)
        banner.tap()
        try wait("The first assistant line did not appear.") { label("您好，请问哪位？").exists }
        try see(label("我是快递。"), "the caller's next line")
    }

    // The host has already verified the completed record by ID. Wait for
    // that caller's detail page before checking its summary section.
    private func checkDetails(_ number: String, hasSummary: Bool) throws {
        let brief = "快递：问东西能不能放门口"
        try tab("通话")
        try openRow(row(number, hasSummary ? brief : "聊了"), "the completed call record")
        try see(app.navigationBars["通话详情"], "call details")
        let details = list.descendants(matching: .any)
        try see(matches(details, [number]), "the selected caller in call details")
        let heading = matches(details, ["AI 问到的"])
        let text = matches(details, [brief])
        if hasSummary {
            try reveal(heading, "the saved summary heading")
            try reveal(text, "the saved summary in call details")
        } else {
            XCTAssertFalse(heading.exists, "The taken-over call has a summary section.")
            XCTAssertFalse(text.exists, "The taken-over call has a summary.")
        }
    }

    func test04ListenAndTakeOver() throws {
        try automaticAssistant("13900000071")
        try openRow(button("旁听"), "start listening")
        try wait("Listening did not start.") { button("旁听").current?.isSelected == true }
        try control("call-listening")
        try openRow(button("我来接"), "take over")
        try see(app.staticTexts["call.duration"].firstMatch, "the live call after takeover")
        try control("call-taken")
        try openRow(button("挂断"), "end the taken-over call")
        try endsQuietly("hangup after takeover")
        try control("call-no-summary")
        try checkDetails("139 0000 0071", hasSummary: false)
    }

    func test05AssistantFinishes() throws {
        try automaticAssistant("13900000072", hidden: true)
        try control("call-observing")
        let transcript = app.scrollViews.containing(NSPredicate(format: "label CONTAINS %@", "我是快递。"))
        try checkCard("副号", in: transcript.firstMatch)
        try see(label("好的，请问有什么事？"), "the assistant's next question")
        try shot("assistant-" + variant)
        try see(label("东西放门口可以吗？"), "the caller's request")
        try see(label("好的，我会转告他。"), "the final assistant line")
        try see(label("AI 接完了，小结在通话记录里"), "the completed summary")
        try control("call-summary")
        try see(tabButton("通话"), "automatic dismissal")
        try checkDetails("139 0000 0072", hasSummary: true)
    }

    func test06AudioRecovery() throws {
        try prepare()
        try incoming()
        try tap("接听")
        try activeCall()
        try control("call-audio-before")
        defer { try? modem("restore-audio", card: modemName) }
        let retry = app.staticTexts["网络不好，正在重连声音…"].firstMatch
        for manual in [false, true] {
            try modem("cut-audio", card: modemName)
            try control("call-audio-cut")
            try see(retry, "audio reconnecting")
            if manual {
                let reconnect = try see(button("重新连接"), "manual audio restart", seconds: 42)
                try shot("audio-lost-" + variant)
                try modem("restore-audio", card: modemName)
                try tap(reconnect, "restart media only")
            } else {
                try shot("audio-retrying-" + variant)
                try modem("restore-audio", card: modemName)
            }
            try control("call-audio-back")
            try wait("No complete audio frame arrived on the replacement socket.") {
                !retry.exists && !button("重新连接").exists && button("挂断").exists
            }
        }
        try shot("audio-restored-" + variant)
        try modem("hangup", card: modemName)
        try see(app.staticTexts["通话结束"].firstMatch, "end after media recovery")
    }

    func test07HideIncomingAndAnswer() throws {
        try prepare()
        try incoming()
        try tap("incoming.hide")
        try tab("短信")
        try see(button("写短信"), "Messages while the call is ringing")
        XCTAssertTrue(tabButton("短信").isSelected)
        let banner = try see(button("incoming.banner"), "the ringing banner on Messages")
        XCTAssertEqual(banner.label, "来电：张师傅")
        try see(button("incoming.banner.answer"), "answer on the banner")
        try see(button("incoming.banner.decline"), "decline on the banner")
        try shot("incoming-hidden-" + variant)
        try tap(banner, "reopen the incoming call")
        try see(button("incoming.hide"), "the reopened full-screen caller")
        try revealIncomingAction("incoming.ringer")
        XCTAssertEqual(button("incoming.ringer").label, "静音铃声")
        try tap("接听")
        try activeCall()
        try modem("hangup", card: modemName)
        try see(app.staticTexts["通话结束"].firstMatch, "end after reopening")
    }

    func test08HangupWhileHidden() throws {
        try prepare()
        try incoming()
        try tap("incoming.hide")
        try see(button("incoming.banner"), "a call still ringing")
        try modem("hangup", card: modemName)
        try wait("The hidden call's banner remained after hangup.") {
            !button("incoming.banner").exists && !button("incoming.hide").exists
        }
        try incoming()
        try tap("incoming.hide")
        try tap("incoming.banner.decline")
        try control("call-declined")
        try see(row("AI 正在替你接", "张师傅"), "assistant after declining from the banner")
        try modem("hangup", card: modemName)
    }

    func test09MuteRingerAndAnswerFromBanner() throws {
        try prepare()
        try incoming()
        try revealIncomingAction("incoming.ringer")
        try tap("incoming.ringer")
        try wait("The ringer control did not change.") { button("incoming.ringer").current?.label == "恢复铃声" }
        try tap("incoming.hide")
        try tap("incoming.banner.answer")
        try activeCall()
        try modem("hangup", card: modemName)
        try see(app.staticTexts["通话结束"].firstMatch, "end after answering from the banner")
    }

    func test10InternationalPrefix() throws {
        try prepare()
        try tab("通话")
        try tap("拨号盘")
        let zero = button("key.0")
        let number = app.staticTexts["dial.number"].firstMatch
        try openRow(zero, "short press zero")
        try wait("Short press should enter 0.") { number.current?.label == "0" }
        try tap("删除")
        try reveal(zero, "zero key")
        zero.press(forDuration: 0.8)
        try wait("Long press should enter only +.") { number.current?.label == "+" }
        try tap("拨号")
        XCTAssertEqual(number.current?.label, "+")
        try openRow(button("key.1"), "country code")
        try reveal(zero, "zero key")
        zero.press(forDuration: 0.8)
        try wait("A second long press should enter 0.") { number.current?.label == "+10" }
        try tap(zero, "short press zero")
        try wait("The international number should be dialable.") {
            number.current?.label == "+100" && button("拨号").isEnabled
        }
    }

    func test11CallWaitingHoldSwapResume() throws {
        try XCTSkipUnless(environment("HOST_VOICE") == "1", "Requires HOST_VOICE=1")
        try prepare()
        try incoming()
        try tap("接听")
        try activeCall()

        // Second incoming call arrives as waiting (老王, 13900000004).
        try modem("call", card: modemName, ["from": "13900000004"])
        try see(label("新来电"), "waiting call header", seconds: 12)
        try see(label("老王"), "waiting caller name")
        try see(button("保持并接听"), "hold and accept button")

        try tap("保持并接听")
        try wait("Waiting dock did not dismiss after tapping hold and accept.", seconds: 4) {
            !button("保持并接听").exists && presentsCall()
        }
        try see(label("已保持 · 张师傅"), "held bar for first call", seconds: 12)
        try see(label("老王"), "active second caller")
        try control("call-waiting-held")

        // Swap back to 张师傅.
        try openRow(button("切换"), "swap back to first call")
        try see(label("已保持 · 老王"), "held bar for second call", seconds: 12)
        try see(label("张师傅"), "active first caller")
        try control("call-waiting-swapped")

        // Remote hangup of 张师傅 auto-resumes 老王.
        try modem("hangup", card: modemName, ["from": "13900000003"])
        try wait("Held bar did not disappear after first call ended.", seconds: 12) {
            !label("已保持 · 老王").exists && button("挂断").exists
        }
        try see(label("老王"), "auto-resumed second caller")
        try control("call-connected")

        try openRow(button("挂断"), "end auto-resumed call")
        try endsQuietly("local hangup after auto-resume")
    }
}
