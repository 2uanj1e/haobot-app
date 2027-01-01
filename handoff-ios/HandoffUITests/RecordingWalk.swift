import XCTest

@MainActor extension WalkCase {
    func openRecordingConfirmation() throws {
        try tab("设置")
        try openRow(row("通话录音"), "recording settings")
        let usage = matches(app.staticTexts, ["录音共 2 个，占用"])
        try reveal(usage, "the recording storage total")
        try shot("settings-recordings")
        try openRow(row("录音保留几天"), "retention choices")
        try see(button("7 天"), "the shortest retention")
        try capturePage("settings-retention")
        let forever = button("永久保留")
        try openRow(forever, "keep recordings forever")
        try wait("Forever must save without a deletion prompt.") {
            forever.current?.isSelected == true && forever.isEnabled && !app.alerts.firstMatch.exists
        }
        try control("recordings-unchanged")
        try reveal(button("7 天"), "shorten to seven days", up: false)
        try tap("7 天")
        try see(app.alerts["缩短录音保留期限？"].buttons["删除并更改"].firstMatch, "destructive confirmation")
        let notice = matches(app.staticTexts, ["将删除 7 天前的 1 个录音（共 ", "删除后找不回来。通话文字记录会保留。"])
        try see(notice, "the server's deletion count and warning")
        try shot("settings-retention-confirm")
    }
}
