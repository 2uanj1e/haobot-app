import XCTest

nonisolated final class CallWalk: WalkCase {
    var variant: String { environment("CALL_VARIANT") }
    var single: Bool { variant == "single-light" }
    var modemName: String { single ? "sim0" : "sim1" }

    @MainActor override func prepare() throws {
        try prepareCall(suggest: false)
    }

    @MainActor private func prepareCall(suggest: Bool, voicemail: Bool = false, initialKey: Bool = false, music: Bool = false) throws {
        guard environment("WALK_PART") == "calls",
              ["single-light", "dual-light", "dual-dark", "dual-large"].contains(variant) else {
            throw WalkIssue("This test requires the calls walk and its simulated gateway.")
        }
        try super.prepare()
        app.launchEnvironment["HANDOFF_CALL_WALK"] = "1"
        if music {
            let live = environment("WALK_LIVE_MUSIC") == "1"
            app.launchEnvironment[live ? "HANDOFF_WALK_LIVE_MUSIC" : "HANDOFF_WALK_MUSIC"] = "1"
        }
        if initialKey {
            app.launchEnvironment["HANDOFF_WALK_QUEUE_KEY"] = "1"
        } else {
            // A test that failed before it turned the greeting off again left it on.
            app.launchArguments += ["-queueSuggestion.speakOnHuman", "NO"]
        }
        if voicemail {
            let raw = environment("WALK_AUDIO_MAILBOX") == "1"
            app.launchEnvironment[raw ? "HANDOFF_WALK_AUDIO_MAILBOX" : "HANDOFF_WALK_VOICEMAIL"] = "1"
        }
        if suggest {
            app.launchEnvironment["HANDOFF_WALK_QUEUE_CUE"] = "1"
        }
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

    /// The keypad of a call. The calls list has a button of the same name, which may
    /// stay in the accessibility tree behind the call.
    private var keypad: XCUIElement {
        app.buttons.matching(NSPredicate(format: "label == %@ AND identifier != %@", "拨号键盘", "calls.dial")).firstMatch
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
        let problems = ["手机到家里的网络不好，正在重连声音…", "这通电话刚刚变了，声音没接上", "声音断了，电话还没挂",
                        "听不到对方了，对方可能已断线", "听不到对方了，电话可能已断"]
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
        try revealIncomingAction("这次不用 AI")
        if variant == "dual-large" { try shot("incoming-actions-" + variant) }
        try tap("这次不用 AI")
        try wait("The AI countdown did not disappear.") { !label("秒后 AI 接").exists && !button("这次不用 AI").exists }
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
        try openRow(keypad, "in-call keypad")
        try openRow(button("key.1"), "DTMF 1")
        try wait("The pressed key is not shown.") { app.staticTexts["call.typed"].firstMatch.current?.label == "1" }
        try shot("keypad-" + variant)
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
        try tap("calls.dial")
        try see(button("key.1"), "dial pad")
        if !single {
            try selectSecondary()
        } else {
            try checkCard("副号", in: app.scrollViews.containing(.button, identifier: "key.1").firstMatch)
        }
        try openRow(button("key.*"), "invalid dial character")
        let formatWarning = app.staticTexts["带 * 或 # 的号码打不了"].firstMatch
        try see(formatWarning, "invalid number warning")
        XCTAssertFalse(button("自动重拨").isEnabled)
        try openRow(button("删除"), "delete a digit")
        for (index, digit) in "13900000000".enumerated() {
            try openRow(button("key." + String(digit)), "on-screen digit")
            if index == 4 || index == 10 {
                XCTAssertFalse(formatWarning.exists)
                XCTAssertTrue(button("拨号").isEnabled)
                XCTAssertTrue(button("自动重拨").isEnabled)
            }
        }
        try reveal(label("139 0000 0000"), "the formatted destination", up: false)
        try shot("dial-" + variant)
        try control("call-ready")
        try openRow(button("拨号"), "dial the simulator")
        let status = try see(app.staticTexts["call.connecting"].firstMatch, "outgoing call waiting for answer", seconds: 2)
        XCTAssertEqual(status.label, "正在呼叫…")
        try shot("connecting-" + variant)
        try control("call-dialing")
        try modem("answer", card: modemName)
        try activeCall()
        try openRow(button("挂断"), "end outgoing call")
        try endsQuietly("local hangup")
        try tap("calls.dial")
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
        try openRow(row(number, hasSummary ? brief : "AI 替你接了"), "the completed call record")
        try see(app.navigationBars["通话详情"], "call details")
        let details = list.descendants(matching: .any)
        try see(matches(details, [number]), "the selected caller in call details")
        let heading = matches(details, ["小结"])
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
        let retry = app.staticTexts["手机到家里的网络不好，正在重连声音…"].firstMatch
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
        XCTAssertEqual(banner.label, single ? "来电：张师傅" : "副号来电：张师傅")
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
        try tap("calls.dial")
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
        try tap("切换")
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

    func test12RedialAndWaitForHuman() throws {
        try prepareCall(suggest: true)
        try tab("通话")
        try tap("calls.dial")
        if !single { try selectSecondary() }
        XCTAssertFalse(button("自动重拨").isEnabled)
        for digit in "13900000000" { try openRow(button("key." + String(digit)), "on-screen digit") }
        try openRow(button("自动重拨"), "start continuous redial")
        try control("call-dialing")
        try see(button("停止重拨"), "redial cancellation")
        if environment("HOST_VOICE") == "1" {
            // The IMS simulator's remote hangup sends 603 Decline, which
            // must end the operation. Busy (486) is tested at the line level.
            try modem("hangup", card: modemName)
            try endsQuietly("remote rejection of an IMS redial")
            try control("call-ready")
            try tap("calls.dial")
            try tap("拨号") // recall the previous number
            try openRow(button("自动重拨"), "start again after explicit rejection")
            try control("call-dialing")
            try see(button("停止重拨"), "new redial cancellation")
        } else {
            // Module NO CARRIER does not identify a rejection.
            try modem("hangup", card: modemName)
            try see(label("第 2 次"), "next attempt without an extra tap", seconds: 18)
        }
        try shot("redial-" + variant)
        try control("call-dialing")
        try modem("answer", card: modemName)
        try activeCall()
        try see(button("call.more"), "more actions for a connected redial")
        try see(button("AI 帮我等"), "local queue suggestion", seconds: 12)
        try shot("queue-suggestion-" + variant)
        try openRow(button("AI 帮我等"), "wait in the queue")
        try see(button("接手"), "resume talking at any time")
        try shot("queue-running-" + variant)
        XCTAssertFalse(keypad.isEnabled)
        try control("call-dtmf")
        try see(label("可能已接通人工客服"), "human detected", seconds: 14)
        try find(label("这里是人工客服"), "the opening transcript")
        try control("call-queue-silent")
        try find(button("call.queue.replay"), "local audio replay")
        try shot("queue-" + variant)
        try tap(button("call.queue.replay"), "play opening")
        try see(label("停止播放"), "start replay playback")
        try scrollCall(to: button("接手"), "take over once the human answers", up: false)
        try tap(button("接手"), "take over once the human answers")
        try wait("Taking over must restore the keypad.") { keypad.isEnabled }
        try control("call-connected")
        try openRow(button("挂断"), "end an answered redial")
        try endsQuietly("hangup after queue")
    }

    func test13ManualQueueInMore() throws {
        try prepare()
        try tab("通话")
        try tap("calls.dial")
        if !single { try selectSecondary() }
        for digit in "13900000000" { try openRow(button("key." + String(digit)), "on-screen digit") }
        try tap("拨号")
        try control("call-dialing")
        try modem("answer", card: modemName)
        try activeCall()
        try see(button("call.more"), "outgoing call actions")
        XCTAssertFalse(button("call.retryConnected").exists)
        XCTAssertFalse(button("AI 帮我等").exists)
        try shot("ordinary-call-" + variant)
        try tap("call.more")
        // iOS includes the note about the cost in the menu item's label.
        try see(row("AI 帮我等"), "manual fallback")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.1)).tap()
        try wait("The menu did not close.") { !row("AI 帮我等").exists }
        // The name below the round button opens it as well.
        button("call.more").coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 1.2)).tap()
        try see(row("AI 帮我等"), "manual fallback from the name")
        try shot("more-queue-" + variant)
        try tap(row("AI 帮我等"), "wait in the queue")
        try see(button("接手"), "manual wait started")
        try tap("接手")
        try wait("Manual takeover restores the keypad.") { keypad.isEnabled }
        XCTAssertFalse(button("AI 帮我等").exists)
        try tap("挂断")
        try endsQuietly("manual queue ended")
    }

    func test14QueueSuggestionSettings() throws {
        try prepare()
        try tab("设置")
        try openRow(row("排队和重拨"), "local queue settings")
        let toggle = app.switches["settings.localQueue"].firstMatch
        try see(toggle, "local suggestions switch")
        let language = app.segmentedControls.buttons["普通话"].firstMatch
        try find(language, "language picker")
        try shot("queue-settings-" + variant)
        try reveal(toggle, "local suggestions switch", up: false)
        try tapSwitch(toggle, "local suggestions")
        try wait("Disabling local suggestions hides language setup.") { !language.exists }
        try tapSwitch(toggle, "local suggestions")
        try find(language, "language picker after re-enabling")
    }

    /// Waits for something that may be further down, as with the largest text.
    private func find(_ e: XCUIElement, _ name: String) throws {
        if !variant.hasSuffix("-large") {
            try see(e, name)
        } else if !button("call.more").exists {
            try reveal(e, name)
        } else {
            try wait("Expected \(name) on the call page.") { e.exists }
            try scrollCall(to: e, name, up: true)
        }
    }

    /// With the largest text the controls take the lower half of the call page,
    /// where an ordinary swipe would start.
    private func scrollCall(to e: XCUIElement, _ name: String, up: Bool) throws {
        for _ in 0..<8 {
            if visible(e) { return }
            let low = app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.46))
            let high = app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.2))
            (up ? low : high).press(forDuration: 0.06, thenDragTo: up ? high : low, withVelocity: .slow, thenHoldForDuration: 0.12)
        }
        throw WalkIssue("Could not find \(name) while scrolling the call page.")
    }

    private func connectRedial(voicemail: Bool) throws {
        try prepareCall(suggest: false, voicemail: voicemail)
        try tab("通话")
        try tap("calls.dial")
        if !single { try selectSecondary() }
        for digit in "13900000000" { try openRow(button("key." + String(digit)), "dial redial fixture") }
        try tap("自动重拨")
        try control("call-dialing")
        try modem("answer", card: modemName)
        try activeCall()
        try see(button("call.retryConnected"), "retry a connected redial")
    }

    func test15MailboxContinuesOnlyAutomaticDial() throws {
        try connectRedial(voicemail: true)
        try shot("voicemail-action-" + variant)
        try control("call-dialing")
        try see(label("第 2 次"), "the second attempt after a mailbox")
        try shot("voicemail-retry-" + variant)
        try tap("停止重拨")
        try endsQuietly("Stop on the second attempt")
        try control("call-ready")
    }

    func test16ManualContinueAfterAnswer() throws {
        try connectRedial(voicemail: false)
        try tap("call.retryConnected")
        try control("call-dialing")
        try see(label("第 2 次"), "manually restarted call")
        try modem("answer", card: modemName)
        try activeCall()
        try openRow(keypad, "keypad protects this call")
        try tap("收起键盘")
        try tap("挂断")
        try endsQuietly("End never restarts the call")
        try control("call-ready")
    }

    func test17ConfirmQueueKeyAndGreeting() throws {
        try prepareCall(suggest: false, initialKey: true)
        try tab("设置")
        try openRow(row("排队和重拨"), "local queue settings")
        let toggle = app.switches["settings.queueGreeting"].firstMatch
        try setGreeting(toggle, on: true)
        try find(label("我是机主的电话助手"), "fixed greeting")
        try find(label("听到真人就放一次"), "when the greeting is played")
        try shot("queue-greeting-settings-" + variant)
        try back()
        try tab("通话")
        try tap("calls.dial")
        if !single { try selectSecondary() }
        for digit in "13900000000" { try openRow(button("key." + String(digit)), "on-screen digit") }
        try tap("拨号")
        try control("call-dialing")
        try modem("answer", card: modemName)
        try activeCall()
        try see(button("call.queue.firstKey"), "explicit offer for a single key")
        if variant.hasSuffix("-large") {
            XCTAssertTrue(button("AI 帮我等").exists) // further down, and the offer is short
        } else {
            try see(button("AI 帮我等"), "start without a first key")
        }
        try shot("queue-initial-" + variant)
        try tap("call.queue.firstKey")
        try control("call-queue-initial")
        try see(label("可能已接通人工客服"), "human detected after the first key", seconds: 14)
        try find(label("这里是人工客服"), "local handoff transcript")
        try control("call-queue-speaking")
        if !variant.hasSuffix("-large") { XCTAssertTrue(button("call.queue.replay").isHittable) }
        try shot("queue-greeting-" + variant)
        try scrollCall(to: button("接手"), "interrupt greeting", up: false)
        try tap(button("接手"), "interrupt greeting")
        try wait("The keypad did not return after greeting.") { keypad.isEnabled }
        try tap("挂断")
        try endsQuietly("after interrupting the greeting")
        try tab("设置")
        try openRow(row("排队和重拨"), "settings after test")
        try setGreeting(toggle, on: false)
    }

    /// A row that only shows above the tab bar would have its tap land on a tab.
    private func setGreeting(_ toggle: XCUIElement, on: Bool) throws {
        try reveal(toggle, "greeting preference")
        for _ in 0..<4 where !fullyAboveTabs(toggle) { swipe(up: true) }
        let value = on ? "1" : "0"
        if (toggle.value as? String) != value { try tapSwitch(toggle, "接通后请客服稍等") }
        try wait("The greeting preference did not change.") { (toggle.value as? String) == value }
    }

    func test18LocalMusicOnlyOffersWaiting() throws {
        try musicOffer(live: false)
    }

    func test19ReceivedMusic() throws {
        try XCTSkipUnless(environment("WALK_LIVE_MUSIC") == "1", "Requires a local replay on a simulated line")
        try musicOffer(live: true)
    }

    // A class 0 SMS (闪信) says what a call is about: before it, or while it rings.
    func test20TextWithCall() throws {
        // The module's SMS are read a little later, and not during a call.
        try XCTSkipUnless(environment("HOST_VOICE") == "1", "Requires HOST_VOICE=1")
        try prepare()
        try modem("flash", card: modemName, ["from": "10690000", "text": "快递员在楼下，请接一下电话"])
        try incoming()
        let texts = app.descendants(matching: .any).matching(identifier: "call.text")
        try see(texts.firstMatch, "the text from before the call")
        XCTAssertTrue(texts.firstMatch.label.contains("快递员在楼下，请接一下电话"))
        XCTAssertTrue(texts.firstMatch.label.contains("短信来自"))
        try modem("flash", card: modemName, ["from": "+8613900000003", "text": "我是张师傅，东西有点大，麻烦开一下单元门"])
        try wait("The text sent while ringing did not appear.") { texts.count == 2 }
        XCTAssertTrue(texts.element(boundBy: 1).label.contains("对方发来的短信"))
        // Neither covers the buttons nor pops up over the page.
        XCTAssertFalse(app.alerts.firstMatch.exists)
        XCTAssertTrue(visible(button("接听")))
        try shot("text-ringing-" + variant)
        try tap("接听")
        try activeCall()
        XCTAssertEqual(texts.count, 2)
        try shot("text-active-" + variant)
        try tap(keypad, "the in-call keypad")
        try wait("The texts stayed beside the keypad.") { texts.count == 0 }
        try modem("hangup", card: modemName)
    }

    // The call page says how the voice gets through and whose signal is bad.
    func test21WhoseSignal() throws {
        try XCTSkipUnless(environment("HOST_VOICE") == "1", "Requires HOST_VOICE=1")
        try prepare()
        try incoming()
        try tap("接听")
        try activeCall()
        let bars = app.images["call.quality"].firstMatch
        let note = app.staticTexts["call.quality.note"].firstMatch
        // A simulator that stood still for a moment has the page blame this side too, for 10 s or more.
        func says(_ text: String?, _ bar: String, seconds: TimeInterval = 40) throws {
            try wait("The call page did not say 「\(text ?? bar)」.", seconds: seconds) {
                bars.current?.label == bar && (text == nil ? !note.exists : note.current?.label == text)
            }
            // The timer stays what it is, and the controls in reach.
            XCTAssertTrue(app.staticTexts["call.duration"].firstMatch.exists)
            XCTAssertTrue(visible(button("挂断")))
        }
        try says(nil, "通话信号良好")
        try shot("signal-good-" + variant)
        defer { for action in ["line-good", "signal-good", "restore-audio"] { try? modem(action, card: modemName) } }

        try modem("line-lossy", card: modemName)
        try says("对方信号很差", "通话信号很差")
        try shot("signal-peer-" + variant)
        try modem("choke-audio", card: modemName)
        try says("你这边和对方信号都不好", "通话信号很差")
        try shot("signal-both-" + variant)
        try modem("line-good", card: modemName)
        try says("你这边信号很差", "通话信号很差")
        try shot("signal-phone-" + variant)
        try modem("restore-audio", card: modemName)
        try says(nil, "通话信号良好")

        try modem("signal-weak", card: modemName)
        try modem("line-lossy", card: modemName)
        try says("家里信号很差", "通话信号很差")
        try shot("signal-home-" + variant)
        try modem("signal-good", card: modemName)
        try modem("line-good", card: modemName)
        try says(nil, "通话信号良好")

        try modem("line-dead", card: modemName)
        try says("听不到对方了，对方可能已断线", "没有通话信号")
        try shot("signal-gone-" + variant)
        try modem("line-good", card: modemName)
        // The voice that was missing still counts for a while, so another note may follow.
        try wait("The page still says that the far end is gone.") {
            (bars.current?.label ?? "没有通话信号") != "没有通话信号" && note.current?.label.hasPrefix("听不到对方了") != true
        }
        try tap("挂断")
        try endsQuietly("after the far end came back")
    }

    func test22DialSearchAndPaste() throws {
        try prepare()
        try tab("通话")
        let record = row("张师傅")
        try reveal(record, "a call in the history")
        record.press(forDuration: 1)
        try tap("拷贝号码")
        try copyFeedback(expected: "13900000003")

        try tap("calls.dial")
        let number = app.staticTexts["dial.number"].firstMatch
        let match = button("dial.match")
        func type(_ digits: String) throws {
            for digit in digits { try openRow(button("key.\(digit)"), "key \(digit)") }
        }
        func shows(_ label: String) throws {
            try wait("Expected the match \(label), found \(match.current?.label ?? "none").") { match.current?.label == label }
        }
        func edit(_ action: String) throws {
            try see(number, "the number")
            number.press(forDuration: 1)
            let item = app.menuItems[action].firstMatch
            try wait("The menu did not offer \(action), only \(app.menuItems.allElementsBoundByIndex.map(\.label)).") { visible(item) }
            item.tap()
        }
        func clear() throws {
            button("删除").press(forDuration: 2.5)
            try wait("The number was not deleted.") { number.current?.label == "输入号码" }
        }
        let five = try frame(of: button("key.5"), named: "key 5")
        func keysStay(_ when: String) throws {
            XCTAssertEqual(try frame(of: button("key.5"), named: "key 5"), five, "The keys moved \(when).")
        }
        let left = try frame(of: button("key.1"), named: "key 1").minX
        let right = try frame(of: button("key.3"), named: "key 3").maxX
        try type("9")
        XCTAssertFalse(match.exists)
        try type("7")
        try shows("张师傅，139 0000 0003，首字母 zs")
        try keysStay("when a match appeared")
        // The row is as wide as the keys: 8, 14 and 2 are its paddings in DialMatches.
        let found = try frame(of: match, named: "the match")
        XCTAssertEqual(found.minX - 8, left, accuracy: 1, "The match is not in line with the keys.")
        XCTAssertEqual(found.maxX + 14, right, accuracy: 1, "The match is not in line with the keys.")
        try shot("dial-match-" + variant)
        try tap(match, "the match")
        try wait("The match did not fill in its number.") { number.current?.label == "139 0000 0003" }
        try shows("张师傅，139 0000 0003，号码")
        try clear()
        try type("5269")
        try shows("老王，139 0000 0004，拼音 lao w")
        try clear()

        try type("139")
        try shows("张师傅，139 0000 0003，号码")
        let others = app.buttons["dial.matches"].firstMatch
        XCTAssertEqual(try frame(of: match, named: "the match").minX - 8, left, accuracy: 1)
        XCTAssertEqual(try frame(of: others, named: "the other matches").maxX + 2, right, accuracy: 1)
        try tap(others, "the other matches")
        try tap(row("老王", "139 0000 0004"), "another match")
        try wait("The other match did not fill in its number.") { number.current?.label == "139 0000 0004" }

        func copyElsewhere(_ text: String) throws {
            XCUIDevice.shared.press(.home)
            try control("paste", json: ["text": text])
            app.activate()
            try see(number, "the dial pad again")
            // A press during the animation back into the app is lost.
            Thread.sleep(forTimeInterval: 1)
        }
        try copyElsewhere("我的电话 138-0013-8000，到了打给我")
        try edit("粘贴")
        // The system's own Paste does not ask whether the app may read it.
        try wait("The number was not found in the pasted sentence, it shows \(number.current?.label ?? "none").", seconds: 3) { number.current?.label == "138 0013 8000" }
        XCTAssertFalse(match.exists)
        try keysStay("under a pasted number")
        try shot("dial-paste-" + variant)
        try edit("拷贝")
        try copyFeedback(expected: "13800138000")

        try copyElsewhere("验证码384921，5分钟内有效")
        try edit("粘贴")
        try see(app.staticTexts["没找到能拨的号码"].firstMatch, "why nothing was pasted")
        XCTAssertEqual(number.current?.label, "138 0013 8000")

        try copyElsewhere("+86 139 0000 0003")
        try edit("粘贴")
        try wait("The number with its country was not pasted.", seconds: 3) { number.current?.label == "+86 139 0000 0003" }
        try shows("张师傅，139 0000 0003，号码")
        try keysStay("under a number with its country")
        try shot("dial-country-" + variant)

        for _ in 0..<12 { try openRow(button("key.5"), "key 5") }
        try keysStay("under a number that is too long")
        XCTAssertEqual(try frame(of: number, named: "the number").width, right - left, accuracy: 1)
        try shot("dial-long-" + variant)
    }

    private func musicOffer(live: Bool) throws {
        try prepareCall(suggest: false, music: true)
        try tab("通话")
        try tap("calls.dial")
        if !single { try selectSecondary() }
        for digit in "13900000000" { try openRow(button("key." + String(digit)), "dial local fixture") }
        try tap("拨号")
        try control("call-dialing")
        try modem("answer", card: modemName)
        try activeCall()
        XCTAssertFalse(button("AI 帮我等").exists)
        if live {
            let menu = Date()
            while Date().timeIntervalSince(menu) < 6 {
                XCTAssertFalse(button("AI 帮我等").exists)
                Thread.sleep(forTimeInterval: 0.2)
            }
        }
        try see(label("听到等候音乐"), "offer after several music windows", seconds: 26)
        try see(button("AI 帮我等"), "local suggestion")
        XCTAssertTrue(keypad.isEnabled)
        XCTAssertFalse(button("接手").exists)
        try shot("queue-music-" + variant)
        try tap("挂断")
        try endsQuietly("never started cloud queue")
    }
}
