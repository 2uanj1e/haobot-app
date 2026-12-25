import XCTest

nonisolated final class OutageWalk: WalkCase {
    @MainActor func testOffline() throws {
        try prepare()
        guard visit("stop-after-sync", {
            try control("recordings-fixture")
            try connected()
            try openRecordingConfirmation()
            try control("offline")
            try wait("The offline preview still allowed deletion.", seconds: 15) {
                button("删除并切换").current?.isEnabled == false
            }
            try shot("offline-retention-confirm")
            try tap("取消")
            try see(label("连上家里才能改"), "the offline recording settings footer")
            XCTAssertFalse(button("7 天").isEnabled)
            try see(label("录音共 2 个，占用"), "the last known storage total")
            try shot("offline-retention")
            try back()
            try reveal(label("录音共 2 个，占用"), "offline recording usage")
            try shot("offline-recordings")
            try back()
            try openRow(row("来电处理"), "loaded call settings after disconnect")
            let quiet = app.switches["免打扰"].firstMatch
            try see(quiet, "loaded quiet hours")
            try see(label("连上家里才能改"), "the offline call settings footer", seconds: 15)
            for control in [quiet, button("直接挂断"), button("交给 AI 问清来意"), button("添加")] {
                XCTAssertEqual(control.current?.isEnabled, false)
            }
            try shot("offline-call-settings")
            app.launch()
            try see(label(bannerText), "the offline banner on cold launch", seconds: 15)
        }) else { return }

        for name in ["light", "dark"] {
            try control("appearance-" + name)
            app.launch()
            try see(label(bannerText), "the offline banner after the appearance change", seconds: 15)
            visit("offline-home-" + name) {
                try tab("首页")
                let title = try homeHeading("连不上家里")
                let banner = app.staticTexts[bannerText].firstMatch
                try see(banner, "the banner under the title")
                try topShot("offline-home-" + name)
                guard try frame(of: banner, named: "the offline banner").minY >= title.maxY - 1 else {
                    throw WalkIssue("The banner overlaps or sits above the large title.")
                }
            }
            visit("offline-messages-" + name) {
                try tab("短信")
                let banner = app.staticTexts[bannerText].firstMatch
                try rootTitle("短信", aboveSearch: true)
                try see(banner, "the banner below search")
                try topShot("offline-search-" + name)
                guard try frame(of: banner, named: "the offline banner").minY >= frame(of: search, named: "search").maxY - 1 else {
                    throw WalkIssue("The offline banner overlaps or sits above search.")
                }
            }
        }

        try control("appearance-light")
        app.launch()
        try see(label(bannerText), "the offline banner after returning to light mode", seconds: 15)
        visit("offline-copy") {
            try tab("短信")
            try see(row("384921"), "the cached bank code")
            try tap("复制")
            try copyFeedback(expected: "384921")
            try see(search, "the SMS list after copying")
        }
        visit("offline-compose") {
            try tab("短信")
            try tap("写短信")
            try see(app.textFields["收件人"], "the offline composer")
            try topShot("offline-compose-top")
            try tap("取消")
        }
        visit("offline-search-thread-send") {
            try tab("短信")
            try findMessages("停水")
            try tap(row("停水"), "the cached search hit")
            try see(app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", "停水")).firstMatch,
                    "the matching cached bubble")
            let timestamp = app.scrollViews.staticTexts.matching(NSPredicate(format: "label MATCHES %@", ".+ [0-9]{2}:[0-9]{2}")).firstMatch
            try topShot("offline-thread-top", first: timestamp)
            let draft = "keep this offline"
            try enter(draft, in: input, named: "offline reply")
            try tap("发送")
            try see(label("连不上家里，没发出去"), "the offline send explanation", seconds: 12)
            guard input.stringValue == draft else { throw WalkIssue("The offline send lost the draft text.") }
            try shot("offline-send")
        }
        visit("offline-recording") {
            app.launch()
            try see(label(bannerText), "the cold-launch offline banner", seconds: 15)
            try tab("通话")
            try topShot("offline-calls-top")
            try openRow(row("张师傅"), "the cached recording call")
            try see(app.navigationBars["通话详情"], "the call detail title")
            try topShot("offline-call-detail-top")
            try reveal(label("连上家里才能听"), "the offline recording explanation")
            let play = button("播放录音")
            guard play.current?.isEnabled == false else { throw WalkIssue("The offline recording control should be disabled.") }
            try shot("offline-recording")
        }
        visit("offline-cards") {
            // The call detail may still be on screen.
            app.launch()
            try see(label(bannerText), "the offline banner", seconds: 15)
            try tab("SIM 卡")
            let rename = row("名称")
            try wait("The cached card name did not appear.") { rename.exists }
            try topShot("offline-card")
            guard rename.current?.isEnabled == false else { throw WalkIssue("The SIM card could still be renamed offline.") }
            try reveal(label("连上家里才能改"), "the card editing explanation")
            guard !button("查一下现在的设置").exists, !row("响多久后接").exists else {
                throw WalkIssue("Online-only carrier controls remained available offline.")
            }
        }
        visit("offline-settings") {
            try tab("设置")
            try see(label("连上家里才能改"), "the offline settings explanation")
            try topShot("offline-settings")
            for title in ["AI 代接", "来电处理", "通话录音", "通知"] {
                // Not the header 通知和显示.
                let entry = list.cells.containing(NSPredicate(format: "label == %@ OR label BEGINSWITH %@", title, title + "、")).firstMatch
                guard entry.exists else { throw WalkIssue("The offline settings row for \(title) was missing.") }
                let actions = entry.buttons.allElementsBoundByIndex.compactMap { $0.current }
                guard let cell = entry.current, (!cell.isEnabled || !actions.isEmpty), !actions.contains(where: { $0.isEnabled }) else {
                    throw WalkIssue("\(title) had an enabled editing action offline.")
                }
            }
        }
        visit("offline-connection") {
            try tab("设置")
            try openRow(row("连接", "断了"), "the connection")
            try see(app.navigationBars["连接"], "the connection's title")
            try topShot("offline-connection-top")
        }
        visit("offline-accessibility-title") {
            app.launchArguments += ["-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryAccessibilityXXXL"]
            app.launch()
            try see(label(bannerText), "the offline banner at accessibility size", seconds: 15)
            try homeHeading("连不上家里")
            try topShot("offline-home-large")
        }
    }

    // Record a resting viewport before scrolling for later controls. The recording
    // screenshot, in contrast, deliberately shows the bottom of a scrolled detail list.
    @MainActor private func topShot(_ name: String, first: XCUIElement? = nil) throws {
        try shot(name)
        let banner = try frame(of: app.staticTexts[bannerText].firstMatch, named: "the offline banner")
        let content = try frame(of: first ?? list.cells.firstMatch, named: "the first content on " + name)
        let gap = content.minY - banner.maxY
        print("WALK-BANNER \(name) banner=\(banner) first=\(content) gap=\(gap) pt")
        if gap < -1 { XCTFail("The offline banner overlaps the first content on \(name) by \(-gap) pt.") }
    }

    @MainActor func testFrozen() throws {
        try prepare()
        visit("frozen-banner") {
            try connected()
            try control("frozen")
            app.terminate()
            let deadline = now + 10
            app.launch()
            try eventually("Cold launch did not display the offline banner within 10 s of launching against the frozen gateway.",
                           until: deadline) { visible(app.staticTexts[bannerText].firstMatch) }
            try homeHeading("连不上家里")
            try topShot("frozen-banner")
        }
    }
}
