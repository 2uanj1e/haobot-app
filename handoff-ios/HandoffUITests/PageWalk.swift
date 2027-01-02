import XCTest

nonisolated final class PageWalk: WalkCase {}

@MainActor extension PageWalk {
    func test01PairingAndHome() {
        page("home", from: "首页") {
            if singleCardWalk { try homeHeading("SIM 卡在线") }
            try capturePage("home")
        }
    }

    func test02Messages() {
        page("messages", from: "短信") {
            try see(row("384921"), "the seeded bank conversation")
            try rootTitle("短信", aboveSearch: true)
            try capturePage("messages")
        }
    }

    func test03UnreadFilter() {
        page("filter", from: "短信") {
            try tap("筛选")
            try see(button("未读"), "the unread filter choice")
            try shot("filter")
            try tap("未读")
            try see(row("384921", "未读"), "the unread bank row")
            try wait("Read conversations remained in the unread filter.") { conversationRows == 1 }
            try shot("unread")
        }
    }

    func test04SearchHit() {
        page("search-hit", from: "短信") {
            try findMessages("停水")
            try see(row("停水"), "the water outage search result")
            try shot("search-hit")
        }
    }

    func test05SearchEmpty() {
        page("search-empty", from: "短信") {
            try findMessages("walk-no-such-sms")
            let empty = app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", "walk-no-such-sms")).firstMatch
            try wait("The empty-search message did not appear.") { onScreen(empty) && conversationRows == 0 }
            try shot("search-empty")
        }
    }

    func test06FailedMessage() {
        page("failed-message", from: "短信") {
            try openRow(row("老王"), "老王's conversation")
            let retry = row("没发出去")
            try see(input, "the thread composer")
            try shot("failed-message")
            // With the normal font these four messages fit. Measure before the first touch.
            if environment("WALK_PART") != "large" {
                let bar = try frame(of: app.navigationBars.firstMatch, named: "the thread navigation bar")
                let timestamp = app.scrollViews.staticTexts.matching(NSPredicate(format: "label MATCHES %@", ".+ [0-9]{2}:[0-9]{2}")).firstMatch
                let first = try frame(of: timestamp, named: "the first thread timestamp")
                if !(-1...44).contains(first.minY - bar.maxY) {
                    XCTFail("The short conversation did not start just below the navigation bar.")
                }
            }
            let firstBubble = app.staticTexts["上次那个羽毛球场还订得到吗？"]
            if !visible(firstBubble) {
                try reveal(firstBubble, "the first message", up: false)
                try shot("failed-message-top")
            }
            try reveal(retry, "the failed message's retry control")
            try tap(retry, "retry")
            try see(app.alerts["再发一次？"], "the retry question")
            try shot("retry-question")
        }
    }

    func test07LongThread() {
        page("long-thread", from: "短信") {
            try openRow(singleCardWalk ? row(newestBill) : row(newestBill, "副号"), "the 10086 bill")
            let bill = matches(app.staticTexts, [newestBill])
            try see(input, "the thread composer")
            try see(bill, "the newest bill")
            try shot("long-thread-newest")
            let gap = try frame(of: input, named: "the composer").minY - frame(of: bill, named: "the newest bubble").maxY
            if !(0...48).contains(gap) { XCTFail("AX newest-text to input gap was \(gap) pt; expected 0–48 pt.") }
            swipe(up: false)
            try wait("No earlier message became visible in the long thread.") {
                app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", "条旧短信"))
                    .allElementsBoundByIndex.contains(where: visible)
            }
            try shot("long-thread-older")
        }

    }

    func test07ThreadMargins() {
        page("thread-margins", from: "首页") {
            let survey = "工号：0000001"
            // Straight to the thread, as from a notification: only then did it open moved sideways.
            app.open(URL(string: "phonehandoff://messages?card=866000000001001&peer=10010")!)
            let newest = matches(app.staticTexts, [survey])
            try see(newest, "the newest survey message")
            try shot("thread-margins")
            // 16 pt to the bubble and 12 pt inside it.
            @MainActor func checkMargins(_ moment: String) throws {
                let left = try frame(of: newest, named: "the newest survey message").minX - app.frame.minX
                if abs(left - 28) > 1 { XCTFail("The text sat \(left) pt from the left edge \(moment); expected 28 pt.") }
            }
            try checkMargins("on entry")
            swipe(up: false)
            swipe(up: true)
            try see(newest, "the newest survey message after scrolling")
            try checkMargins("after scrolling")
            newest.press(forDuration: 1)
            try tap("选择文字")
            try see(app.textViews["selectableText"].firstMatch, "the selectable text in the bubble")
            try shot("select-text")
        }
    }

    func test08LinkMenu() {
        page("link-menu", from: "短信") {
            let body = "查看通知 https://example.com/walk"
            try modem("sms", ["from": "95555", "text": body])
            try tap(row(body), "the incoming link conversation")
            let bubble = app.staticTexts[body].firstMatch
            try see(bubble, "the incoming link bubble").press(forDuration: 1)
            try see(button("打开 example.com"), "the link action in the bubble menu")
            try shot("link-menu")
        }
    }

    func test09Compose() {
        page("compose", from: "短信") {
            try tap("写短信")
            let recipient = app.textFields["收件人"]
            try see(recipient, "the empty recipient field")
            try centeredTitle("写短信")
            try capturePage("compose-empty")
            try reveal(recipient, "the empty recipient field", up: false)
            try enter("abc", in: recipient, named: "recipient", paste: true)
            try see(label("只能填号码"), "the invalid recipient hint")
            try reveal(input, "the SMS body")
            let text = "The water supply will be off on Saturday morning while the building team repairs the pipes. Please fill a few bottles on Friday evening. We will send another message when the water is back."
            try enter(text, in: input, named: "two-part text")
            try reveal(label("会分成 2 条发"), "the two-part SMS count", up: false)
            try shot("compose-two-parts")
            try tap("取消")
            try see(app.alerts.buttons["保留"].firstMatch, "the choice to keep the draft")
            try see(app.alerts.buttons["删除"].firstMatch, "the choice to delete the draft")
            try shot("compose-cancel")
        }
    }

    func test10ContactPicker() {
        page("contact-picker", from: "短信") {
            try tap("写短信")
            try tap("从通讯录选择号码")
            let picker = app.navigationBars.matching(NSPredicate(format: "identifier IN %@ OR label IN %@",
                ["联系人", "通讯录", "Contacts", "选择联系人"], ["联系人", "通讯录", "Contacts", "选择联系人"])).firstMatch
            try wait("The system contact picker did not appear.", seconds: 30) {
                picker.exists || (search.exists && !visible(app.textFields["收件人"]))
            }
            try shot("contact-picker")
        }
    }

    func test11AllCalls() {
        callList("全部", "all", "张师傅")
    }

    func test12MissedCalls() {
        callList("未接", "missed", "未接，响了", excluding: "张师傅")
    }

    func test13AssistantCalls() {
        callList("AI 代接", "assistant", "张师傅", excluding: "未接，响了")
    }

    func test14DeliveryCall() {
        page("delivery-call", from: "通话") {
            try openRow(row("张师傅"), "张师傅's call")
            try see(label("张师傅"), "the call detail")
            try centeredTitle("通话详情")
            try capturePage("delivery-call")
            let play = button("播放录音")
            if !visible(play) { try reveal(play, "the recording", up: false) }
            try tap(play, "play recording")
            try see(button("暂停录音"), "the playing recording")
            try shot("recording-playing")
        }
    }

    func test15MissedCall() {
        page("missed-call", from: "通话") {
            try openRow(row("未接，响了"), "the missed call")
            try see(app.navigationBars.buttons.firstMatch, "the missed call detail navigation")
            try capturePage("missed-call")
            try reveal(label("未接，响了"), "the missed call outcome", up: false)
        }
    }

    func test16PrimaryCard() {
        cardInformation("主号", "primary")
    }

    func test18SecondaryCard() {
        cardInformation("副号", "secondary")
    }

    func test20Rename() {
        page("rename", from: "SIM 卡") {
            try openRow(row("名称"), "the card name")
            try see(app.alerts["改名"], "the rename question")
            try shot("rename")
        }
    }

    func test21Forwarding() {
        page("forwarding", from: "SIM 卡") {
            let ask = button("查一下现在的设置")
            try reveal(ask, "the forwarding query")
            try shot("forwarding-before-query")
            // Keep the disposable carrier from replying between the tap and the screenshot.
            try control("hold-forwarding")
            do {
                try tap(ask, "ask for forwarding settings")
                try see(label("正在问运营商"), "the in-progress carrier query")
                try shot("forwarding-asking")
            } catch {
                try control("resume-forwarding")
                throw error
            }
            try control("resume-forwarding")
            let toggle = app.switches.matching(NSPredicate(format: "label CONTAINS %@", "所有来电")).firstMatch
            try wait("The carrier did not return the forwarding rules.", seconds: 50) { toggle.exists }
            try reveal(toggle, "the loaded forwarding rules")
            try shot("forwarding-loaded")
            let footer = matches(app.staticTexts, ["运营商按呼出收费"])
            if !fullyAboveTabs(footer) {
                for _ in 0..<8 {
                    let before = footer.current?.frame
                    swipe(up: true)
                    if fullyAboveTabs(footer) { break }
                    if let before, let after = footer.current?.frame, abs(before.minY - after.minY) <= 1 { break }
                }
                if !fullyAboveTabs(footer) {
                    XCTFail("Carrier notice \(String(describing: footer.current?.frame)) did not clear the tab controls at \(tabControlsTop) pt.")
                }
                try shot("forwarding-loaded-bottom")
            }
            try reveal(toggle, "the first forwarding rule", up: false)
            try tapSwitch(toggle, "所有来电")
            try see(app.alerts.textFields["号码"].firstMatch, "the forwarding destination field")
            try shot("forwarding-number")
        }
    }

    func test22Settings() {
        page("settings", from: "设置") {
            try see(row("AI 代接"), "the loaded settings")
            try capturePage("settings")
        }
    }

    func test23Notifications() {
        settingsPage("通知", "notifications")
    }

    func test24General() {
        page("settings-about", from: "设置") {
            try openRow(row("关于"), "About")
            try centeredTitle("关于")
            let version = NSPredicate(format: "label MATCHES %@ OR value MATCHES %@", #"(版本.*)?0\.\d+\.\d+"#, #"0\.\d+\.\d+"#)
            try see(app.descendants(matching: .any).matching(version).firstMatch, "a version with the number of commits")
            try capturePage("settings-about")
        }
        page("settings-advanced", from: "设置") {
            try openRow(row("高级"), "Advanced")
            try centeredTitle("高级")
            try capturePage("settings-advanced")
            try openRow(row("日志"), "the log")
            try centeredTitle("日志")
            try capturePage("settings-log")
        }
    }

    func test25Assistant() {
        settingsPage("AI 代接", "assistant")
    }

    func test26RingDelay() {
        assistantPage("响多久后接", "ring-delay")
    }

    func test27Greeting() {
        assistantPage("开场白", "greeting", textKey: "greeting")
    }

    func test28Owner() {
        assistantPage("怎么称呼你", "owner", textKey: "ownerName")
    }

    func test29Instructions() {
        assistantPage("想让它知道的事", "instructions", textKey: "instructions")
    }

    func test30Retention() throws {
        try control("recordings-fixture")
        pairedVisit("settings-retention") {
            try openRecordingConfirmation()
            try tap("取消")
            try wait("Cancellation did not dismiss the preview.") { !app.alerts.firstMatch.exists }
            try control("recordings-unchanged")
            try reveal(button("永久保留"), "the retained choice")
            XCTAssertTrue(button("永久保留").isSelected)
        }
    }

    func test31DailyLimit() {
        assistantPage("每天最多接几通", "daily-limit")
    }

    func test32CallerLimit() {
        assistantPage("同一个号码每天最多接几通", "caller-limit")
    }

    func test33Duration() {
        assistantPage("每通最长", "duration")
    }

    func test34Style() {
        menuPage("说话风格", "正式", "style")
    }

    func test35Record() {
        menuPage("录哪些电话", "全录", "record", in: "通话录音")
    }

    func test36Disconnect() {
        page("disconnect", from: "设置") {
            try openRow(row("连接"), "the connection")
            try centeredTitle("连接")
            try capturePage("settings-connection")
            try openRow(row("移除这台手机"), "remove this phone")
            let alert = app.alerts["移除这台手机？"]
            try see(alert.buttons["移除"], "the removal confirmation")
            let cancel = try see(alert.buttons["取消"], "the cancel button")
            try shot("disconnect-question")
            try tap(cancel, "cancel the removal")
            try wait("Cancelling the removal did not return to the connection.") {
                !alert.exists && visible(row("移除这台手机"))
            }
        }
    }

    func test37RootTitleAlignment() throws {
        try prepare()
        try connected()
        var firstY: CGFloat?
        for (tabName, file) in [("首页", "home"), ("短信", "messages"), ("通话", "calls"), ("SIM 卡", "cards"), ("设置", "settings")] {
            visit("title-" + file) {
                try tab(tabName)
                do {
                    let rect = try tabName == "首页" ? homeHeading(singleCardWalk ? "SIM 卡在线" : "两张卡都在线") : rootTitle(tabName, aboveSearch: tabName == "短信")
                    if tabName == "首页" { firstY = rect.minY }
                    else if let firstY, abs(rect.minY - firstY) > 2 {
                        XCTFail("\(tabName) title starts at \(rect.minY) pt, Home at \(firstY) pt.")
                    }
                } catch { XCTFail(error.localizedDescription) }
                if environment("WALK_PART") == "light" {
                    swipe(up: true)
                    try shot(file + "-after-scroll")
                }
            }
        }
    }

    func test38LongCardStatus() throws {
        try prepare()
        try connected()
        try control("long-card-title")
        visit("long-card-status") {
            // The title leaves out a card that is turned off; its row says so.
            try see(label("主号在线"), "the status of the card in use", seconds: 15)
            try homeHeading("主号在线")
            try shot("home-long-card-status")
            try reveal(row(String(repeating: "家庭短信备用号码", count: 3), "已停用"), "the complete 24-character card name and its status")
        }
        try control("restore-card-title")
    }

    func test39CallRules() throws {
        try control("rules-pages")
        page("settings-call-rules", from: "设置") {
            try openRow(row("来电处理"), "call settings")
            try see(button("交给 AI 问清来意"), "the decline choices")
            try capturePage("settings-call-rules")
            try reveal(row("隐藏号码", "交给 AI"), "the hidden caller rule")
            try openRow(row("139 0000 0003", "送货联系", "只响铃"), "the existing number rule")
            try see(app.navigationBars["编辑规则"], "edit rule")
            let number = try see(app.textFields["rule.number"].firstMatch, "the existing number")
            XCTAssertEqual(number.stringValue, "13900000003")
            try capturePage("settings-edit-rule")
        }
    }

    func test40AddCallRule() throws {
        try control("rules-pages")
        page("settings-add-rule", from: "设置") {
            try openRow(row("来电处理"), "call settings")
            try see(button("交给 AI 问清来意"), "the loaded settings")
            try openRow(button("添加号码规则"), "add a number rule")
            try see(app.navigationBars["添加规则"], "add rule")
            try see(app.textFields["rule.number"].firstMatch, "number field")
            XCTAssertFalse(button("保存").isEnabled)
            try capturePage("settings-add-rule")
            let hidden = app.switches["隐藏号码的来电"].firstMatch
            try reveal(hidden, "hidden caller switch", up: false)
            try tapSwitch(hidden, "隐藏号码的来电")
            try wait("The new hidden rule still required a number.") {
                !app.textFields["rule.number"].exists && button("保存").current?.isEnabled == true
            }
            try shot("settings-hidden-rule")
        }
    }

    func test41FocusQuiet() throws {
        try control("rules-focus")
        page("settings-focus", from: "设置") {
            try openRow(row("来电处理"), "call settings")
            try see(button("交给 AI 问清来意"), "the loaded settings")
            try reveal(label("正在免打扰，跟着专注模式"), "Focus from the simulated gateway")
            // The zone is only named on a phone set to another one.
            let local = TimeZone.current.secondsFromGMT() == 8 * 3600
            try reveal(label(local ? "最晚到" : "最迟至北京时间"), "the Focus expiry")
            try shot("settings-focus")

            // The fixture's schedule runs from 23:00 to 07:00, so either can follow.
            let withoutOverride = ["现在开始免打扰", "到点后也继续免打扰"]
            let toggle = button("quiet.toggle")
            try reveal(toggle, "end temporary quiet mode")
            XCTAssertEqual(toggle.label, "结束免打扰")
            try tap(toggle, "return to the schedule")
            try wait("The Focus override stayed on.") {
                withoutOverride.contains(toggle.current?.label ?? "") && toggle.isEnabled
            }
            try tap(toggle, "enable manual quiet mode")
            try wait("The manual override did not save.") {
                toggle.current?.label == "结束免打扰" && toggle.isEnabled
            }
            try reveal(label("正在免打扰，手动开的"), "manual quiet mode", up: false)
            try shot("settings-focus-manual")
            try reveal(toggle, "end manual quiet mode")
            try tap(toggle, "restore the schedule")
            try wait("Manual quiet mode stayed on.") {
                withoutOverride.contains(toggle.current?.label ?? "") && toggle.isEnabled
            }
            try openRow(row("跟随 iPhone 专注模式"), "how to follow a Focus")
            try reveal(label("选「打开时」"), "Focus-on instructions")
            try shot("settings-focus-automation")
            try reveal(label("选「关闭时」"), "Focus-off instructions")
            try reveal(button("quiet.shortcuts"), "the button that opens Shortcuts")
            try shot("settings-focus-shortcuts")
        }
    }

    /// From one tab to the other only the contents change: both lists put every row in the same place.
    func test42ListsLineUp() throws {
        try prepare()
        try connected()
        // The largest text runs on for as many lines as it needs, so there the rows cannot match.
        guard environment("WALK_PART") != "large" else { return }
        let page = app.launchArguments
        for (size, name) in [("L", "lists"), ("XS", "lists-small"), ("XXXL", "lists-big")] {
            visit(name) {
                app.launchArguments = page + ["-showsCallSound", "YES",
                                              "-UIPreferredContentSizeCategoryName", "UICTContentSizeCategory" + size]
                app.launch()
                try tab("短信")
                try see(row("702618"), "the seeded railway code")
                try shot(name + "-messages")
                let messages = rowPlaces
                let field = try frame(of: search, named: "the search field")
                try tab("通话")
                try see(row("未接，响了"), "the seeded missed call")
                try shot(name + "-calls")
                let calls = rowPlaces
                let filter = try frame(of: app.segmentedControls.firstMatch, named: "the filter")
                print("WALK-LISTS \(size) messages=\(messages) calls=\(calls) search=\(field) filter=\(filter)")
                XCTAssertEqual(filter.midY, field.midY, accuracy: 1, "The filter is not where the search field is, size \(size).")
                XCTAssertGreaterThan(min(messages.count, calls.count), 4)
                for (index, (message, call)) in zip(messages, calls).enumerated() {
                    XCTAssertEqual(message.minY, call.minY, accuracy: 0.5, "Row \(index) moves from tab to tab, size \(size).")
                    XCTAssertEqual(message.height, call.height, accuracy: 0.5, "Row \(index) changes its height, size \(size).")
                }
            }
        }
    }

    /// A filter chosen far down the list shows its newest conversation, not the middle of what is left.
    func test43FilterStartsAtTop() throws {
        try prepare()
        try connected()
        guard ["light", "dark"].contains(environment("WALK_PART")) else { return } // needs two cards
        visit("filter-from-below") {
            app.launchArguments += ["-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryXXXL"]
            app.launch()
            try tab("短信")
            let newest = row("招商银行")
            try see(newest, "the newest conversation")
            for _ in 0..<2 { swipe(up: true) }
            try wait("The list of messages did not scroll.") {
                (newest.current?.frame.minY ?? -1) < (search.current?.frame.minY ?? 0)
            }
            try tap("筛选")
            try tap("主号")
            try wait("The filtered list does not start at its newest conversation.") {
                (newest.current?.frame.minY ?? -1) > (search.current?.frame.maxY ?? .infinity)
            }
            try shot("filter-from-below")
        }
    }

    /// Runs last: it deletes the missed call.
    func test44EmptyListsLineUp() throws {
        try prepare()
        try connected()
        guard environment("WALK_PART") != "large" else { return }
        visit("lists-empty") {
            try tab("短信")
            let read = button("全部已读")
            if read.exists {
                try tap(read, "mark all as read")
                let confirm = app.alerts.buttons["全部已读"].firstMatch
                if confirm.waitForExistence(timeout: 1) { try tap(confirm, "the confirmation") }
                try wait("The button that marks all as read stayed.") { !read.exists }
            }
            try tap("筛选")
            try tap("未读")
            let noMessages = try see(app.staticTexts["没有未读短信"].firstMatch, "the empty list of messages")
            try shot("lists-empty-messages")
            let message = try frame(of: noMessages, named: "the text of the empty messages")
            try tab("通话")
            try tap("未接")
            let missed = row("未接，响了")
            try see(missed, "the seeded missed call").swipeLeft()
            try tap("删除")
            try tap(app.alerts.buttons["删除"].firstMatch, "the deletion")
            try wait("The missed call was not deleted.", seconds: 15) { !missed.exists }
            let noCalls = try see(app.staticTexts["没有未接来电"].firstMatch, "the empty list of calls")
            try shot("lists-empty-calls")
            let call = try frame(of: noCalls, named: "the text of the empty calls")
            XCTAssertEqual(message.midY, call.midY, accuracy: 0.5, "The text of an empty list moves from tab to tab.")
        }
    }
}

@MainActor private extension PageWalk {
    func page(_ name: String, from tabName: String, _ body: () throws -> Void) {
        pairedVisit(name) {
            try tab(tabName)
            try body()
        }
    }

    func pairedVisit(_ name: String, _ body: () throws -> Void) {
        let largePages = ["home", "messages", "filter", "compose", "calls-all", "calls-missed", "calls-assistant",
                          "delivery-call", "missed-call", "card-primary", "settings-ring-delay",
                          "settings-call-rules", "settings-add-rule", "settings-retention"]
        let repeatAtLargestSize = singleCardWalk && largePages.contains(name)
        for large in repeatAtLargestSize ? [false, true] : [false] {
            visit(name) {
                try prepare()
                if large { useLargestText() }
                try connected(pairingScreenshot: true)
                try body()
            }
        }
    }

    // Set up only the disposable simulator gateway; the card page still loads the setting itself.
    func openCard(_ card: String) throws {
        try control("card-pickers")
        try tab("SIM 卡")
        if singleCardWalk {
            try see(row("名称", "主号"), "the only card")
            XCTAssertFalse(app.segmentedControls.firstMatch.exists, "One card should have no card selector.")
            try see(matches(list.cells.firstMatch.buttons, ["名称"]), "the name row at the top of the single-card list")
            return
        }
        let choice = app.segmentedControls.buttons[card].firstMatch
        try tap(choice.exists ? choice : label(card), "select " + card)
    }

    func callList(_ filter: String, _ name: String, _ fragment: String, excluding: String? = nil) {
        page("calls-" + name, from: "通话") {
            let choice = button(filter)
            try tap(choice.exists ? choice : app.staticTexts[filter].firstMatch, filter)
            let expected = row(fragment)
            if !visible(expected) {
                try shot("calls-" + name + "-filter")
                try reveal(expected, "a seeded call for " + filter)
            }
            try see(expected, "a seeded call for " + filter)
            if let excluding {
                XCTAssertFalse(row(excluding).exists, "Found an excluded call under " + filter)
            }
            try capturePage("calls-" + name)
        }
    }

    func cardInformation(_ card: String, _ name: String) {
        pairedVisit("card-" + name) {
            try openCard(card)
            try see(row("名称", card), "the selected card's name")
            try capturePage("card-" + name)
        }
    }

    func settingsPage(_ title: String, _ name: String) {
        page("settings-" + name, from: "设置") {
            try openRow(row(title), title)
            try centeredTitle(title)
            try capturePage("settings-" + name)
        }
    }

    func assistantPage(_ title: String, _ name: String, textKey: String? = nil) {
        page("settings-" + name, from: "设置") {
            try openRow(row("AI 代接"), "AI settings")
            let link = textKey.map { app.descendants(matching: .any)["assistant.text." + $0].firstMatch } ?? row(title)
            try reveal(link, title)
            if !fullyAboveTabs(link) { swipe(up: true) }
            try openRow(link, title)
            try see(app.navigationBars[title], title + " page")
            try capturePage("settings-" + name)
            if name == "owner" {
                try enter("Walk", in: app.textFields[title].firstMatch, named: title)
                try see(app.keyboards.firstMatch, "the keyboard")
                try shot("settings-text-edited")
            }
        }
    }

    func menuPage(_ title: String, _ choice: String, _ name: String, in parent: String = "AI 代接") {
        page("settings-" + name, from: "设置") {
            try openRow(row(parent), parent)
            let picker = row(title)
            try reveal(picker, title)
            if !fullyAboveTabs(picker) {
                swipe(up: true)
                guard fullyAboveTabs(picker) else { throw WalkIssue(title + " is obscured by the tab bar.") }
            }
            try tap(picker, title)
            try see(button(choice), title + " menu")
            try shot("settings-" + name)
        }
    }
}
