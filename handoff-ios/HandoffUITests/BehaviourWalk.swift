import XCTest

nonisolated final class BehaviourWalk: WalkCase {
    @MainActor override func finish() throws {
        if testRun?.failureCount == 0, app.state == .runningForeground,
           let number = name.range(of: "test[0-9]{2}", options: .regularExpression) {
            try shot("behaviour-" + name[number].suffix(2))
        }
        try super.finish()
    }

    @MainActor override func prepare() throws {
        try super.prepare()
        try connected()
    }
}

@MainActor extension BehaviourWalk {
    func test01IncomingCodeAtTop() throws {
        try prepare()
        visit("incoming-code") {
            try tab("短信")
            let deadline = now + 5
            try modem("sms", ["from": "95555", "text": "【招商银行】验证码742916，五分钟内有效。"])
            let top = firstConversation
            let bank = matches(top.buttons, ["742916"])
            let copy = top.buttons["拷贝"]
            try eventually("The first SMS row did not show the new code and its Copy button within 5 s.", until: deadline) {
                visible(bank) && bank.current?.label.contains("7 4 2 9 1 6") == true && visible(copy)
            }
        }
    }

    func test02CopyIncludingEdges() throws {
        try prepare()
        for page in ["短信", "首页"] {
            for point in ["center", "left", "right", "top", "bottom"] {
                visit("copy-\(page == "短信" ? "messages" : "home")-\(point)") {
                    try tab(page)
                    let cell = list.cells.containing(.button, identifier: "拷贝").firstMatch
                    let copy = cell.buttons["拷贝"].firstMatch
                    try reveal(copy, "the code's Copy button")
                    let toast = app.staticTexts["已拷贝"].firstMatch
                    try wait("The previous copy feedback did not clear.") { !toast.exists }
                    let labels = cell.buttons.allElementsBoundByIndex.map(\.label).joined(separator: " ")
                    guard let code = ["742916", "384921", "702618"].first(where: { labels.contains($0) }) else {
                        throw WalkIssue("The Copy row did not expose a fixture code.")
                    }
                    let f = try frame(of: copy, named: "Copy")
                    var x = f.width / 2, y = f.height / 2
                    switch point {
                    case "left": x = 3
                    case "right": x = f.width - 3
                    case "top": y = 3
                    case "bottom": y = f.height - 3
                    default: break
                    }
                    copy.coordinate(withNormalizedOffset: .zero).withOffset(CGVector(dx: x, dy: y)).tap()
                    try copyFeedback(expected: code)
                    guard tabButton(page).current?.isSelected == true, visible(copy) else {
                        throw WalkIssue("Tapping \(point) of Copy navigated away from \(page).")
                    }
                }
            }
        }
    }

    func test03CancelAndConfirmDeletion() throws {
        try prepare()
        for (page, fragment, name) in [("短信", "12306", "sms"), ("通话", "已拒接", "call")] {
            visit("delete-" + name) {
                try tab(page)
                let item = row(fragment)
                for confirm in [false, true] {
                    try reveal(item, "the " + name + " row")
                    item.swipeLeft()
                    try tap("删除")
                    let dialog = app.alerts.firstMatch
                    try see(dialog, "the deletion question")
                    try tap(dialog.buttons[confirm ? "删除" : "取消"], "the deletion decision")
                    if confirm {
                        try wait("The deleted \(name) row still exists.") { !item.exists }
                    } else {
                        try see(item, "the same \(name) row after cancelling")
                    }
                }
            }
        }
    }

    func test04ThreadScrollAndSend() throws {
        try prepare()
        visit("thread-scroll") {
            try tab("短信")
            try openRow(row(newestBill, "副号"), "the long secondary-card thread")
            try see(app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", newestBill)).firstMatch,
                    "the newest seeded message on entry")
            swipe(up: false)
            swipe(up: false)
            let older = app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", "条旧短信"))
            let viewport = try frame(of: app.scrollViews.firstMatch, named: "the thread").insetBy(dx: 0, dy: 20)
            let anchor = older.allElementsBoundByIndex.lazy.compactMap { $0.current }.first {
                !$0.frame.isEmpty && viewport.contains($0.frame)
            }
            guard let anchor else { throw WalkIssue("No old message was fully visible after scrolling up.") }
            let same = app.staticTexts[anchor.label].firstMatch
            let y = anchor.frame.midY
            try modem("sms", card: "sim1", ["from": "10086", "text": "walk-incoming-at-anchor"])
            // A quiet screen alone would also pass if the incoming SMS had never synced.
            try control("thread-arrival")
            guard let after = same.current, abs(after.frame.midY - y) <= 3 else {
                throw WalkIssue("The old message moved when the incoming SMS synced.")
            }
            try enter("walk-reply", in: input, named: "the thread input")
            try tap("发送")
            let sent = app.staticTexts["walk-reply"].firstMatch
            try see(sent, "the outgoing bubble at the bottom")
            let incoming = app.staticTexts["walk-incoming-at-anchor"].firstMatch
            try see(incoming, "the preceding incoming bubble")
            // It may still be on its way up.
            try see(app.keyboards.firstMatch, "the keyboard after sending")
            guard let sentFrame = sent.current?.frame, let preceding = incoming.current?.frame,
                  sentFrame.midY > preceding.midY, visible(app.keyboards.firstMatch),
                  !(input.stringValue ?? "").contains("walk-reply") else {
                throw WalkIssue("Sending should clear the input, put the reply last and leave the keyboard up.")
            }
        }
    }

    func test04ThreadSelectText() throws {
        try prepare()
        let survey = "工号：0000001"
        let bubble = matches(app.staticTexts, [survey])
        let text = app.textViews["selectableText"].firstMatch
        // The bubble turns into selectable text in its place, with everything selected.
        func select() throws -> CGRect {
            let before = try frame(of: bubble, named: "the survey message")
            bubble.press(forDuration: 1)
            try tap("选择文字")
            // The system's menu may miss a tap while it is still opening.
            if !text.waitForExistence(timeout: 2), button("选择文字").exists { try tap("选择文字") }
            let after = try frame(of: see(text, "the selectable text"), named: "the selectable text")
            guard abs(after.minX - before.minX) <= 1, abs(after.minY - before.minY) <= 1, abs(after.height - before.height) <= 1 else {
                throw WalkIssue("The text moved from \(before) to \(after) when selecting.")
            }
            return after
        }
        func ended(_ how: String) throws {
            try wait("The selection stayed after \(how).") { !text.exists && visible(bubble) }
        }
        visit("select-text") {
            try tab("短信")
            try openRow(row(survey), "the survey thread")
            try see(bubble, "the newest survey message")
            guard let body = bubble.current?.label else { throw WalkIssue("The bubble has no text.") }
            let place = try select()
            // Drag the first handle down to the second line.
            let corner = app.coordinate(withNormalizedOffset: .zero).withOffset(CGVector(dx: place.minX, dy: place.minY))
            corner.withOffset(CGVector(dx: 0, dy: -4)).press(
                forDuration: 0.1, thenDragTo: corner.withOffset(CGVector(dx: 80, dy: 34)), withVelocity: .slow, thenHoldForDuration: 0.3)
            try shot("select-text-part")
            try tap(app.menuItems["拷贝"].firstMatch, "拷贝 for the selected part")
            try see(app.staticTexts["已拷贝"].firstMatch, "the copy confirmation")
            let copied = String(decoding: try control("pasteboard"), as: UTF8.self)
            guard !copied.isEmpty, copied.count < body.count, body.hasSuffix(copied) else {
                throw WalkIssue("Expected the end of the message on the clipboard, found \(copied.count) of \(body.count) characters.")
            }
            try ended("copying")
            _ = try select()
            app.scrollViews.firstMatch.coordinate(withNormalizedOffset: CGVector(dx: 0.95, dy: 0.5)).tap()
            try ended("tapping beside the bubble")
            _ = try select()
            try tap(input, "the thread input")
            try ended("tapping the input")
            try back()
        }
        visit("call-while-selecting") {
            try tab("短信")
            try openRow(row(survey), "the survey thread")
            _ = try select()
            try modem("call", ["from": "13900000004"])
            try see(button("接听"), "the incoming call", seconds: 12)
            try modem("hangup")
            try wait("The call page stayed.", seconds: 15) { !button("接听").exists }
            try ended("a call")
            try back()
        }
    }

    func test05SearchOpensAtOldMessage() throws {
        try prepare()
        visit("old-search-result") {
            try tab("短信")
            let term = "第 1 条旧短信"
            try findMessages(term)
            try tap(row("副号", term), "the oldest matching result on the secondary card")
            try see(app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", term)).firstMatch,
                    "the matching old bubble without scrolling")
            try see(input, "the thread input after opening the search result")
        }
    }

    func test06ControlsSurviveStatusUpdates() throws {
        try prepare()
        visit("stable-filter") {
            try tab("短信")
            try tap("筛选")
            try staysOpen(button("未读"), "filter menu")
            try tap("全部")
        }
        visit("stable-swipe") {
            try tab("短信")
            let item = row("验证码")
            try see(item, "the bank row").swipeLeft()
            try staysOpen(button("删除"), "row swipe actions")
        }
        visit("stable-rename") {
            try tab("SIM 卡")
            try openRow(row("名称"), "the card name")
            try staysOpen(app.alerts["改名"], "rename question")
        }
    }

    private func staysOpen(_ element: XCUIElement, _ name: String) throws {
        try see(element, name)
        let deadline = now + 8
        repeat {
            guard visible(element) else { throw WalkIssue("The \(name) closed within eight seconds.") }
            RunLoop.current.run(until: Date(timeIntervalSinceNow: 0.15))
        } while now < deadline
        guard visible(element) else { throw WalkIssue("The " + name + " closed at eight seconds.") }
    }

    func test07ComposeKeepDiscardAndSend() throws {
        try prepare()
        visit("compose-draft") {
            try tab("短信")
            try tap("写短信")
            let draft = "keep this draft"
            try enter(draft, in: input, named: "draft")
            try tap("取消")
            try tap("继续写")
            try wait("Going back to the draft lost it.") { input.stringValue == draft }
            try tap("取消")
            try tap("保留")
            try tap("写短信")
            try wait("The retained draft was missing.") { input.stringValue == draft }
            try tap("取消")
            // The keyboard's own key can have this name as well.
            try tap(app.alerts.buttons["删除"].firstMatch, "删除 for the draft")
            try tap("写短信")
            try see(input, "the reopened composer")
            guard let empty = input.current, ["", "短信"].contains(empty.value as? String ?? "") else { throw WalkIssue("The discarded draft was still present.") }
            let number = "13800000077"
            try enter(number, in: app.textFields["收件人"], named: "a new recipient")
            try enter("new conversation", in: input, named: "message")
            try tap("发送")
            try see(app.staticTexts["new conversation"].firstMatch, "the sent message in the new thread", seconds: 12)
            try see(label("138 0000 0077"), "the new recipient's thread title")
            guard !app.textFields["收件人"].exists else { throw WalkIssue("The compose sheet remained open after sending.") }
        }
    }

    func test08TabBarAfterBackAndEdgeSwipe() throws {
        try prepare()
        for gesture in [false, true] {
            visit(gesture ? "edge-back" : "back-button") {
                try tab("短信")
                try openRow(row("老王"), "老王's conversation")
                try see(input, "the thread input")
                guard !visible(tabs) else { throw WalkIssue("The tab bar remained visible inside the thread.") }
                if gesture {
                    let start = app.coordinate(withNormalizedOffset: CGVector(dx: 0, dy: 0.5)).withOffset(CGVector(dx: 2, dy: 0))
                    start.press(forDuration: 0.05, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.85, dy: 0.5)))
                } else { try back() }
                try see(tabButton("短信"), "the SMS tab after returning")
                try see(search, "the SMS list after returning")
            }
        }
    }

    func test09MissedCallAndBadge() throws {
        app.launchEnvironment["HANDOFF_CALL_WALK"] = "1"
        try prepare()
        visit("missed-call-and-badge") {
            try tab("通话")
            let calls = tabButton("通话")
            @MainActor func hasBadge() -> Bool {
                guard let info = calls.current else { return false }
                let value = (info.value as? String ?? "") + info.label
                return value.range(of: "[1-9][0-9]*", options: .regularExpression) != nil
            }
            try wait("Opening call history did not clear the existing badge.") { !hasBadge() }
            try tab("首页")
            try modem("call", ["from": "13900000005"]) // no other test leaves a missed call from here
            do {
                // The button first: until it is there, the name may be found in
                // the banner on its way out, whose place fails the hit test.
                try see(button("接听"), "the ringing call's answer button", seconds: 12)
                try see(app.staticTexts["139 0000 0005"].firstMatch, "the caller on the full-screen incoming call")
                try control("history-ringing")
            } catch {
                try? modem("hangup")
                throw error
            }
            let deadline = now + 5
            try modem("hangup")
            let callback = row("139 0000 0005", "未接") // no length if it rang for less than a second
            try eventually("The missed call and its badge did not reach 待回电 within 5 s.", until: deadline) {
                callback.exists && label("待回电").exists && hasBadge()
            }
            // A hit test fails while the call page still covers the row on its way out.
            try settlePage()
            try see(callback, "the missed call in 待回电")
            try tab("通话")
            try see(row("139 0000 0005", "未接"), "the missed call in 通话")
            try wait("Opening 通话 did not clear the new missed call badge.") { !hasBadge() }
        }
    }

    func test10RecordingTransport() throws {
        try prepare()
        visit("recording-transport") {
            try tab("通话")
            try openRow(row("张师傅"), "张师傅's call")
            let play = button("播放录音")
            try reveal(play, "the recording")
            let slider = app.sliders["播放进度"].firstMatch
            try wait("The recording's length did not appear before playing.") { slider.stringValue == "0 秒，共 6 秒" }
            try tap(play, "the recording")
            try see(button("暂停录音"), "the pause control")
            guard let start = slider.stringValue else { throw WalkIssue("The player did not expose a position.") }
            XCTAssertTrue(start.hasSuffix("，共 6 秒"), "Expected the loaded six-second recording.")
            try wait("The playing recording did not advance.", seconds: 4) { slider.stringValue.map { $0 != start } == true }
            try tap("暂停录音")
            try see(button("播放录音"), "the paused play control")
            guard let paused = slider.stringValue else { throw WalkIssue("The paused position disappeared.") }
            let deadline = now + 1.25
            repeat {
                guard slider.stringValue == paused else { throw WalkIssue("The elapsed value changed after Pause.") }
                RunLoop.current.run(until: Date(timeIntervalSinceNow: 0.1))
            } while now < deadline
            XCTAssertEqual(slider.stringValue, paused)
            try see(slider, "the seek slider").adjust(toNormalizedSliderPosition: 0.85)
            try wait("Seeking did not move the paused recording.") { slider.stringValue.map { $0 != paused } == true }
            guard visible(button("播放录音")) else { throw WalkIssue("Seeking resumed the paused recording.") }
        }
    }

    func test10ExportRecording() throws {
        app.launchEnvironment["HANDOFF_CALL_WALK"] = "1"
        try prepare()
        visit("recording-export") {
            try tab("通话")
            try openRow(row("张师傅"), "张师傅's call")
            let export = button("导出录音")
            try reveal(export, "the export button")
            let sheet = app.otherElements["ActivityListView"].firstMatch
            @MainActor func open() throws {
                try tap(export, "the export button")
                try wait("The system's share sheet did not open.", seconds: 15) { visible(sheet) }
                try see(matches(app.descendants(matching: .any), ["通话录音-张师傅-"]), "the recording's file name")
            }

            // Leaving the app while the recording downloads must not lose the export.
            try control("hold-forwarding")
            try tap(export, "the export button")
            try see(button("正在导出录音"), "the progress of the download")
            XCUIDevice.shared.press(.home)
            try wait("The app stayed in front.") { app.state != .runningForeground }
            app.activate()
            try see(button("正在导出录音"), "the download after coming back")
            try control("resume-forwarding")
            try wait("The export was lost by leaving the app.", seconds: 15) { visible(sheet) }
            try shot("recording-share")
            app.swipeDown(velocity: .fast)
            try wait("The share sheet did not close.") { !sheet.exists }
            try tap("播放录音")
            try see(button("暂停录音"), "the pause control after exporting")

            // Opening a notification leads to another tab.
            try open()
            XCTAssertFalse(button("暂停录音").exists, "Exporting did not stop the recording.")
            // XCUIApplication.open would launch the app again, without the sheet.
            XCUIDevice.shared.system.open(URL(string: "phonehandoff://messages?card=866000000001001&peer=10010")!)
            try wait("The share sheet covered the messages.", seconds: 10) {
                !sheet.exists && !export.exists && app.navigationBars.buttons["BackButton"].exists
            }
            try shot("recording-share-left")
            try back() // the tab bar is hidden in a conversation
            try tab("通话")
            try wait("The share sheet came back with its tab.") { visible(export) && !sheet.exists }

            // And one for another call, to that call's page in the same tab.
            try open()
            XCUIDevice.shared.system.open(URL(string: "phonehandoff://calls?record=7")!)
            try wait("The share sheet covered the other call.", seconds: 10) {
                !sheet.exists && !export.exists && visible(label("0755 1234 5678"))
            }
            try back()
            try openRow(row("张师傅"), "张师傅's call")
            try reveal(export, "the export button")

            // A call takes the sheet's place, and its page opens.
            try open()
            try modem("call", ["from": "13900000084"])
            try see(button("接听"), "the incoming call over the share sheet", seconds: 10)
            XCTAssertFalse(sheet.exists)
            try modem("hangup")
            try wait("The call's page stayed.", seconds: 10) { !button("接听").exists && visible(export) }
        }
    }

    func test11SettingPersistence() throws {
        try prepare()
        visit("setting-text") {
            try tab("设置")
            try openRow(row("AI 代接"), "AI settings")
            let name = "怎么称呼你"
            let ownerLink = app.descendants(matching: .any)["assistant.text.ownerName"].firstMatch
            let editor = app.textFields[name].firstMatch
            try openRow(ownerLink, name)
            try see(editor, name + " editor")
            guard let initial = editor.current else { throw WalkIssue("The text editor disappeared.") }
            let original = initial.value as? String ?? ""
            try enter("X", in: editor, named: name)
            try tap("取消")
            try openRow(ownerLink, name)
            try wait("Cancelling changed the saved text.") { editor.current.map { ($0.value as? String ?? "") == original } == true }
            try enter("Z", in: editor, named: name)
            let edited = editor.stringValue
            guard let edited, edited != original else { throw WalkIssue("The text did not change before saving.") }
            try tap("保存")
            try see(ownerLink, "AI settings after saving")
            app.launch()
            try tab("设置")
            try openRow(row("AI 代接"), "AI settings after relaunch")
            try openRow(ownerLink, name)
            try wait("The saved text did not survive reopening.") { editor.stringValue == edited }
            try back()
            try back()
        }
        visit("setting-switch") {
            try tab("设置")
            try openRow(row("通知"), "notification settings")
            let toggle = app.switches["短信"].firstMatch
            try see(toggle, "the 短信 switch")
            let previous = toggle.stringValue
            guard ["0", "1"].contains(previous) else { throw WalkIssue("The notification switch has no on/off value.") }
            let wanted = previous == "1" ? "0" : "1"
            try tapSwitch(toggle, "短信")
            try wait("The switch did not change.") { toggle.stringValue == wanted }
            app.launch()
            try tab("设置")
            try openRow(row("通知"), "notification settings after relaunch")
            try wait("The switch lost its value after reopening.") { toggle.stringValue == wanted }
        }
    }

    func test12RefusedContacts() throws {
        try prepare()
        visit("contacts-denied") {
            try control("contacts")
            app.launch()
            try tab("设置")
            let toggle = app.switches["显示通讯录里的名字"].firstMatch
            try tapSwitch(toggle, "显示通讯录里的名字")
            let refuse = NSPredicate(format: "label IN %@", ["不允许", "拒绝", "不共享", "不共享联系人", "不共享任何联系人",
                "Don’t Allow", "Don't Allow", "Don’t Share", "Don't Share", "Don’t Share Contacts", "Don't Share Contacts"])
            try wait("The system did not offer to deny access to contacts.", seconds: 15) {
                for system in [springboard, app] {
                    let deny = system.buttons.matching(refuse).firstMatch
                    if deny.exists && deny.isHittable { deny.tap(); return true }
                    let next = system.buttons.matching(NSPredicate(format: "label IN %@", ["继续", "Continue"])).firstMatch
                    if next.exists && next.isHittable { next.tap(); break }
                }
                return false
            }
            try see(button("没有通讯录权限，去 iPhone 设置里打开"), "the reason contacts cannot be shown")
            guard toggle.stringValue == "0" else { throw WalkIssue("The contacts switch stayed on after access was refused.") }
        }
    }

    func test13CallHandling() throws {
        try control("rules-start")
        app.launchEnvironment["HANDOFF_CALL_WALK"] = "1"
        try prepare()
        visit("call-handling") {
            try tab("设置")
            try openRow(row("来电处理"), "call settings")
            try tap("直接挂断")
            try control("rules-decline")
            try modem("call", ["from": "13900000081"])
            try tap("拒接")
            try control("rules-declined")
            try wait("Declining did not return to call settings.") {
                !button("接听").exists && !row("AI 正在替你接").exists && visible(button("直接挂断"))
            }

            let quiet = app.switches["每天定时"].firstMatch
            try tapSwitch(quiet, "每天定时")
            try control("rules-quiet")
            try shot("settings-quiet-now")
            try modem("call", ["from": "13900000082"])
            try see(row("AI 正在替你接", "139 0000 0082"), "immediate quiet-hours pickup", seconds: 5)
            try control("rules-immediate")
            try modem("hangup")
            try control("rules-idle")

            // An idle simulated modem can answer before a ringing snapshot
            // reaches the phone. During its real recovery interval a second
            // call is visibly silent even with more than 3 seconds to pickup.
            try modem("call", ["from": "13900000083"])
            try see(label("免打扰中，没有响铃"), "silent incoming call")
            try shot("settings-quiet-incoming")
            try see(row("AI 正在替你接", "139 0000 0083"), "pickup when the modem is ready", seconds: 20)
            try modem("hangup")
            try control("rules-idle")
            try tapSwitch(quiet, "每天定时")
            try wait("Quiet hours did not turn off.") { quiet.stringValue == "0" && quiet.isEnabled }

            try addHangupRule()
            try see(app.navigationBars["来电处理"], "saved rule")
            try control("rules-saved")
            try addHangupRule()
            let alert = app.alerts["没能保存"]
            try see(alert.staticTexts["139 0000 0002 已经有规则了"].firstMatch, "the server's duplicate error")
            try shot("settings-duplicate-rule")
            try tap(alert.buttons["知道了"], "dismiss duplicate warning")
            XCTAssertEqual(app.textFields["rule.number"].firstMatch.stringValue, "13900000002")
            try tap("取消")
            try control("rules-saved")

            try tab("通话")
            try modem("call", ["from": "13900000002"])
            let record = row("139 0000 0002", "按你的规则挂断了")
            try wait("The call rule did not produce the expected history entry.", seconds: 10) {
                if button("接听").exists { return true }
                return visible(record)
            }
            guard !button("接听").exists else { throw WalkIssue("A blocked call opened the incoming screen.") }
            try control("rules-blocked")
            try tab("首页")
            XCTAssertFalse(visible(row("139 0000 0002")), "Blocked caller offered for callback on Home.")
            try tab("通话")
            try tap(record, "the blocked call record")
            let rule = row("来电规则", "直接挂断")
            try reveal(rule, "the caller's rule")
            try shot("call-detail-rule")
            try tap(rule, "the caller's rule")
            try see(app.navigationBars["编辑规则"], "the existing rule from call details")
            XCTAssertEqual(app.textFields["rule.number"].firstMatch.stringValue, "13900000002")
            try tap(app.segmentedControls.buttons["只响铃"].firstMatch, "change the existing rule")
            try tap("保存")
            try control("rules-edited")
            try see(row("来电规则", "只响铃"), "updated call detail rule")
            try see(app.staticTexts["按你的规则挂断了"].firstMatch, "the original outcome after editing")
            try tab("设置")
            let saved = row("139 0000 0002", "只响铃")
            try reveal(saved, "the rule to remove")
            saved.swipeLeft()
            try tap("删除")
            try control("rules-deleted")
            try wait("The deleted rule stayed in the list.") { !saved.exists }
        }
    }

    private func addHangupRule() throws {
        try openRow(button("添加号码规则"), "add a number rule")
        try tap(app.segmentedControls.buttons["直接挂断"].firstMatch, "hangup rule")
        let number = app.textFields["rule.number"].firstMatch
        try tap(number, "the rule number")
        try enterPhoneNumber("13900000002", in: number)
        try tap("保存")
    }

    func test14ForwardingOnAndOff() throws {
        let link = URLComponents(string: environment("PAIR_LINK"))
        guard environment("WALK_PART") == "behaviour" || singleCardWalk,
              link?.queryItems?.first(where: { $0.name == "server" })?.value == "http://127.0.0.1:9191" else {
            throw WalkIssue("Forwarding requires the walk's HTTP simulator gateway on 127.0.0.1:9191.")
        }
        try control("forwarding-simulator")
        try super.prepare()
        app.launchArguments += ["-lastForwardingNumber", ""]
        try connected()
        visit("forwarding-on-and-off") {
            let reasons = ["所有来电", "占线时", "没人接时", "打不通时"]
            let number = "13800000077"
            try askPrimaryForwarding()
            for name in reasons {
                try tapSwitch(forwardingRule(name, on: false), name)
                let question = app.alerts["转到哪个号码？"]
                let field = question.textFields.firstMatch
                do {
                    try see(field, "the forwarding destination")
                    try enterPhoneNumber(number, in: field)
                    try tap(question.buttons["打开"], "confirm forwarding")
                    try wait("The 转到哪个号码？ alert stayed open after tapping 打开 for " + name) { !question.exists }
                } catch {
                    let exists = field.exists
                    let snapshot = exists ? try? field.snapshot() : nil
                    throw WalkIssue("\(error.localizedDescription) Field exists=\(exists), value=\(String(reflecting: snapshot?.value)), " +
                                    "placeholderValue=\(String(reflecting: snapshot?.placeholderValue)), label=\(String(reflecting: snapshot?.label))")
                }
                try tapSwitch(forwardingRule(name, on: true), name)
                _ = try forwardingRule(name, on: false)
            }
            try tab("首页")
            app.launch() // A fresh CardStore offers the query again.
            try askPrimaryForwarding()
            for name in reasons { _ = try forwardingRule(name, on: false) }
        }
    }

    private func enterPhoneNumber(_ number: String, in field: XCUIElement) throws {
        let keyboard = app.keyboards.firstMatch
        try wait("The phone keypad did not appear.") { keyboard.exists }
        let keys = keyboard.descendants(matching: .any)
        let screen = app.frame
        let origin = app.coordinate(withNormalizedOffset: .zero)
        // Tapping a key element makes XCTest treat the open alert as an interruption.
        @MainActor func center(of key: XCUIElement, named name: String) throws -> XCUICoordinate {
            let rect = try frame(of: key, named: name)
            return origin.withOffset(CGVector(dx: rect.midX - screen.minX, dy: rect.midY - screen.minY))
        }
        var centers: [Character: XCUICoordinate] = [:]
        let digits = try number.map { digit in
            if let saved = centers[digit] { return saved }
            let text = String(digit)
            let key = keys.matching(NSPredicate(format: "identifier == %@ OR label BEGINSWITH %@", text, text)).firstMatch
            let point = try center(of: key, named: "keypad " + text)
            centers[digit] = point
            return point
        }
        for point in digits { point.tap() }
        try wait("The keypad did not enter the number.", seconds: 4) { field.stringValue == number }
    }

    private func askPrimaryForwarding() throws {
        try tab("设置")
        try openRow(row("连接"), "the connection")
        let address = NSPredicate(format: "(label == %@ AND value == %@) OR label MATCHES %@",
                                  "地址", "127.0.0.1:9191", #"(?:地址[，、,:：\s]+)?127\.0\.0\.1:9191"#)
        try see(app.descendants(matching: .any).matching(address).firstMatch, "the paired simulator address")
        try tab("SIM 卡")
        if !singleCardWalk { try tap(app.segmentedControls.buttons["主号"].firstMatch, "主号") }
        try see(row("名称", "主号"), "the primary card’s settings")
        try openRow(button("查一下现在的设置"), "the forwarding query")
    }

    private func forwardingRule(_ name: String, on: Bool) throws -> XCUIElement {
        let toggle = matches(app.switches, [name])
        try wait("The simulator did not return forwarding settings.", seconds: 50) {
            app.switches.matching(NSPredicate(format: "label BEGINSWITH %@", "所有来电")).firstMatch.exists || toggle.exists
        }
        try reveal(toggle, name)
        if !fullyAboveTabs(toggle) { swipe(up: true) }
        try wait("Unexpected forwarding state or destination for " + name, seconds: 50) {
            guard let state = toggle.current, state.value as? String == (on ? "1" : "0") else { return false }
            return on ? state.label.contains("转到 138 0000 0077") : !state.label.contains("转到")
        }
        return toggle
    }

    /// Moves a card between the host and the module; while the host is shut out, the card says so.
    func test15VoiceLine() throws {
        try prepare()
        visit("voice-line") {
            try openLine()
            if voiceLine("走主机").current?.isSelected != true { try switchLine(to: "走主机") }
            try settled("走主机")
            try modem("ims-down")
            try wait("The card did not say that calls cannot reach it.", seconds: 30) {
                voiceLine("走主机").current?.label.contains("接不到电话") == true
            }
            try see(label("主机没登记上"), "why calls cannot reach it")
            try shot("line-down")
            try tab("首页")
            try see(label("主号：接不到电话"), "the home heading about the card")
            try openLine()
            try modem("ims-up")
            try openRow(button("再试一次"), "trying again")
            try settled("走主机")
            guard !button("再试一次").exists else { throw WalkIssue("A working line still offers to try again.") }
            try switchLine(to: "走模组")
            try settled("走模组")
        }
        visit("voice-line-in-call") {
            try openLine()
            try modem("call", ["from": "13900000004"])
            try wait("The line could be switched during a call.", seconds: 15) { voiceLine("走主机").current?.isEnabled == false }
            try modem("hangup")
        }
    }

    private func voiceLine(_ name: String) -> XCUIElement {
        app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", name)).firstMatch
    }

    private func openLine() throws {
        try tab("SIM 卡")
        try tap(app.segmentedControls.buttons["主号"].firstMatch, "主号")
        try reveal(voiceLine("走模组"), "the card's lines")
        if !fullyAboveTabs(voiceLine("走模组")) { swipe(up: true) }
    }

    private func switchLine(to name: String) throws {
        try tap(voiceLine(name), name)
        let question = app.alerts["改成" + name + "？"]
        try see(question, "the question before switching")
        try shot("line-question")
        try tap(question.buttons["切换"], "confirm switching")
        try wait("The card did not say it is switching.") { voiceLine(name).current?.label.contains("切换中") == true }
        try shot("line-switching")
    }

    private func settled(_ name: String) throws {
        try wait(name + " did not work after switching.", seconds: 60) {
            guard let line = voiceLine(name).current else { return false }
            return line.isSelected && line.label == name
        }
    }

    // Off until asked for, then on every page that shows a call.
    func test16CallSound() throws {
        app.launchEnvironment["HANDOFF_CALL_WALK"] = "1"
        try prepare()
        visit("call-sound") {
            // A walk that failed halfway leaves it on in the simulator.
            if try soundSwitch().stringValue == "1" { try turnSound(false) }
            try recordedSound(false)
            try liveSound(false)
            try turnSound(true)
            try recordedSound(true)
            try liveSound(true)
            try turnSound(false)
            try recordedSound(false)
        }
    }

    private func soundSwitch() throws -> XCUIElement {
        try tab("设置")
        if !app.navigationBars["高级"].exists { try openRow(row("高级"), "Advanced") }
        let toggle = app.switches["settings.callSound"].firstMatch
        try reveal(toggle, "the codec switch")
        return toggle
    }

    private func turnSound(_ on: Bool) throws {
        let toggle = try soundSwitch()
        guard toggle.stringValue == (on ? "0" : "1") else { throw WalkIssue("The codec switch was \(on ? "on" : "off").") }
        try tapSwitch(toggle, "显示通话编码")
        try wait("The codec switch did not change.") { toggle.stringValue == (on ? "1" : "0") }
        if on { try shot("call-sound-setting") }
    }

    private func recordedSound(_ shown: Bool) throws {
        try tab("通话")
        let evs = row("老王", "呼出 48 秒")
        try reveal(evs, "a call over EVS")
        guard row("老王", "呼出 48 秒", "EVS · 32 kHz").exists == shown else {
            throw WalkIssue("The call list \(shown ? "lacks" : "shows") the codec.")
        }
        if shown { try shot("call-sound-list") }
        try tap(evs, "the call's details")
        try see(app.navigationBars["通话详情"], "the call's details")
        guard label("EVS · 32 kHz").exists == shown else {
            throw WalkIssue("The call's details \(shown ? "lack" : "show") the codec.")
        }
        if shown { try shot("call-sound-detail") }
        try back()
    }

    private func liveSound(_ shown: Bool) throws {
        let sound = app.staticTexts["call.sound"].firstMatch
        try modem("call", ["from": "13900000004"])
        try see(button("接听"), "incoming call", seconds: 12)
        try tap("接听")
        try see(app.staticTexts["call.duration"].firstMatch, "call duration", seconds: 22)
        if shown {
            try see(sound, "what the call's voice comes in", seconds: 12)
            try wait("The call did not say its sample rate.") { sound.current?.label.contains("kHz") == true }
            try shot("call-sound-live")
        } else {
            guard !visible(sound) else { throw WalkIssue("The codec showed without being turned on.") }
        }
        try modem("hangup")
        try wait("The call page stayed.", seconds: 15) { !button("挂断").exists }
    }

    // Removal ends the pairing used by the other behaviour cases.
    func test17RemovedPhone() throws {
        try prepare()
        visit("removed-phone") {
            try control("remove")
            try see(label(pairingTitle), "the pairing page after admin removal", seconds: 20)
            try see(label("这台手机在网页上被移除了，要用请重新扫码"), "the removal explanation")
        }
    }
}
