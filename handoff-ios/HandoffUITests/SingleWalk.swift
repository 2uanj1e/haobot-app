import XCTest

// Applied to each captured viewport, including scrolled content and open menus.
@MainActor extension WalkCase {
    func checkSingleCardLabels() throws {
        let traffic = tabButton("短信").current?.isSelected == true || tabButton("通话").current?.isSelected == true
            || input.exists || app.navigationBars["通话详情"].exists
        let forbidden = ["副号", "两张卡", "所有的卡", "每张卡"] + (traffic ? ["主号", "SIM 卡"] : [])
        let screen = try app.snapshot()
        func check(_ node: any XCUIElementSnapshot) throws {
            if [.tabBar, .keyboard, .statusBar].contains(node.elementType) { return }
            if !node.frame.isEmpty && node.frame.intersects(screen.frame) {
                for text in [node.label, node.value as? String ?? ""] {
                    if let label = forbidden.first(where: { text.contains($0) }) {
                        throw WalkIssue("A single-card page unexpectedly displayed 「" + label + "」.")
                    }
                }
            }
            for child in node.children { try check(child) }
        }
        try check(screen)
    }
}

nonisolated final class SingleWalk: WalkCase {
    @MainActor override func prepare() throws {
        guard singleCardWalk else { throw WalkIssue("This test requires the single-card fixture.") }
        try super.prepare()
        try connected()
    }
}

@MainActor extension SingleWalk {
    func test01SendFromOnlyCard() throws {
        try prepare()
        visit("single-send") {
            try tab("短信")
            try tap("写短信")
            try see(input, "the single-card composer")
            try checkSingleCardLabels()
            try enter("13800000077", in: app.textFields["收件人"], named: "recipient")
            let body = "walk single-card SMS"
            try enter(body, in: input, named: "message")
            try tap("发送")
            try see(label("138 0000 0077"), "the sent thread", seconds: 12)
            try see(app.staticTexts[body].firstMatch, "the sent bubble")
            try wait("The single-card SMS was pending or failed.") {
                !label("发送中").exists && !row("没发出去").exists && !app.textFields["收件人"].exists
            }
            try control("single-sms-sent")
            try shot("single-sent")
        }
    }

    func test02CardSettings() throws {
        try prepare()
        try control("card-pickers")
        visit("single-ai") {
            try tab("SIM 卡")
            let toggle = app.switches["AI 代接"].firstMatch
            try reveal(toggle, "AI 代接")
            guard let original = toggle.stringValue, ["0", "1"].contains(original) else {
                throw WalkIssue("The only card did not expose its AI switch.")
            }
            for wanted in [original == "1" ? "0" : "1", original] {
                try tapSwitch(toggle, "AI 代接")
                try wait("The AI setting was not saved.") { toggle.stringValue == wanted && toggle.isEnabled }
                app.launch()
                try tab("SIM 卡")
                try reveal(toggle, "the reloaded AI switch")
                guard toggle.stringValue == wanted else { throw WalkIssue("The card lost its AI setting.") }
            }
            try shot("single-ai")
        }
        visit("single-ring-delay") {
            app.launch()
            try tab("设置")
            try openRow(row("AI 代接"), "AI settings")
            try openRow(row("响多久后接"), "the ring delay")
            try see(button("5 秒"), "ring delay choices")
            guard let initial = app.buttons.allElementsBoundByIndex.first(where: {
                $0.label.hasSuffix(" 秒") && $0.isSelected
            })?.label else { throw WalkIssue("The picker did not mark the current ring delay.") }
            for choice in [initial == "5 秒" ? "10 秒" : "5 秒", initial] {
                try openRow(button(choice), choice)
                try wait("The delay choice did not save.") {
                    button(choice).current?.isSelected == true && button(choice).current?.isEnabled == true
                }
                app.launch()
                try tab("设置")
                try openRow(row("AI 代接"), "AI settings after relaunch")
                try openRow(row("响多久后接", choice), "the reloaded ring delay")
                try wait("The picker did not retain the delay.") { button(choice).current?.isSelected == true }
                try checkSingleCardLabels()
            }
            try shot("single-delay-saved")
        }
    }

    func test03RenameOnlyCard() throws {
        try prepare()
        visit("single-rename") {
            try tab("SIM 卡")
            try openRow(row("名称", "主号"), "the only card's name")
            let alert = app.alerts["改名"]
            let field = alert.textFields.firstMatch
            try enter("Walk", in: field, named: "card name", paste: true)
            guard let edited = field.stringValue, edited.contains("Walk") else { throw WalkIssue("Missing edited name.") }
            try tap(alert.buttons["改名"], "save the name")
            try wait("The renamed card did not return.") { !alert.exists && row("名称", edited).exists }
            app.launch()
            try see(row(edited), "the persisted name on Home", seconds: 20)
            try tab("SIM 卡")
            try see(row("名称", edited), "the persisted name on SIM 卡")
            try shot("single-renamed")
        }
        try control("restore-primary-name")
    }
}
