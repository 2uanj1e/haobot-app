import Synchronization
import UIKit
import XCTest

struct WalkIssue: LocalizedError {
    let message: String
    init(_ message: String) { self.message = message }
    var errorDescription: String? { message }
}

nonisolated class WalkCase: XCTestCase {
    @MainActor lazy var app = XCUIApplication()
    @MainActor lazy var springboard = XCUIApplication(bundleIdentifier: "com.apple.springboard")
    let pairingTitle = "连上家里的号码托管"
    /// On home, the lists and their details.
    let bannerText = "连不上家里，下面是手机上存的"
    /// On the SIM card page and in the settings.
    let settingsBannerText = "连不上家里，连上才能改"
    let newestBill = "您本月话费账单已出"
    @MainActor var sequence = 0

    func environment(_ name: String) -> String {
        let env = ProcessInfo.processInfo.environment
        return env[name] ?? env["TEST_RUNNER_" + name] ?? ""
    }

    var singleCardWalk: Bool { environment("WALK_PART") == "single" }

    override func setUp() {
        super.setUp()
        continueAfterFailure = true
    }

    @MainActor func prepare() throws {
        // Register the synchronous overload. XCTest can call teardown from a different queue.
        let cleanup: @MainActor @Sendable () throws -> Void = {
            try self.finish()
        }
        addTeardownBlock {
            if Thread.isMainThread { try MainActor.assumeIsolated(cleanup) }
            else { try DispatchQueue.main.sync { try cleanup() } }
        }
        app.launchArguments = ["-AppleLanguages", "(zh-Hans)", "-AppleLocale", "zh_CN", "-HandoffWalk", "YES"]
        if environment("WALK_PART") == "large" {
            useLargestText()
        }
    }

    @MainActor func useLargestText() {
        app.launchArguments += ["-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryAccessibilityXXXL"]
    }

    @MainActor func finish() throws {}
}

@MainActor extension WalkCase {
    private struct TitleFrame: Equatable {
        let label: String
        let frame: CGRect
    }

    private func titleFrames() -> [TitleFrame]? {
        guard let screen = try? app.snapshot() else { return nil }
        var frames: [TitleFrame] = []
        func collect(_ node: any XCUIElementSnapshot, insideBar: Bool) {
            let bar = node.elementType == .navigationBar
            if bar || (insideBar && !node.label.isEmpty) {
                if !node.frame.isEmpty && node.frame.intersects(screen.frame) {
                    frames.append(TitleFrame(label: node.label, frame: node.frame))
                }
            }
            for child in node.children { collect(child, insideBar: insideBar || bar) }
        }
        collect(screen, insideBar: false)
        // The search UI, a system sheet or an accessibility-size page can have no title.
        if frames.isEmpty {
            let surface = screen.children.last(where: { !$0.frame.isEmpty }) ?? screen
            frames.append(TitleFrame(label: surface.identifier, frame: surface.frame))
        }
        return frames
    }

    func settlePage() throws {
        var sample = titleFrames()
        var sampledAt = now
        try wait("The navigation title did not settle before the screenshot.") {
            guard now - sampledAt >= 0.3 else { return false }
            let next = titleFrames()
            defer { sample = next; sampledAt = now }
            return next != nil && sample == next
        }
    }

    func shot(_ name: String) throws {
        try settlePage()
        sequence += 1
        let screenshot = XCUIScreen.main.screenshot()
        let png = screenshot.pngRepresentation
        let attachment = XCTAttachment(data: png, uniformTypeIdentifier: "public.png")
        let large = singleCardWalk && app.launchArguments.contains("UICTContentSizeCategoryAccessibilityXXXL")
        let title = String(format: "walk-%02d-", sequence) + name + (large ? "-large" : "")
        attachment.name = title
        attachment.lifetime = .keepAlways
        add(attachment)
        // An interrupted XCTest can lose all attachments before it finalizes the xcresult.
        // The host discards these temporary copies after a normal manifest export.
        let folder = FileManager.default.temporaryDirectory.appendingPathComponent("walk-" + environment("WALK_RUN"))
        try? FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        let stamp = Int64(Date.now.timeIntervalSince1970 * 1000)
        try? png.write(to: folder.appendingPathComponent("\(stamp)-\(title).png"), options: .atomic)
        if singleCardWalk { try checkSingleCardLabels() }
        let home = name.hasPrefix("offline-home-") || name == "frozen-banner"
        let appearanceCheck = home || name.hasPrefix("offline-search-") || (name == "home" && environment("WALK_PART") == "dark")
        if appearanceCheck {
            guard let image = screenshot.image.cgImage else { throw WalkIssue("The screenshot pixels could not be read.") }
            let pixels = WalkPixels(image: image, screen: app.frame)
            let dark = name.hasSuffix("-dark") || environment("WALK_PART") == "dark"
            if pixels.isDark() != dark { XCTFail("The actual pixels of \(name) do not match its requested appearance.") }
            if home {
                let title = try rootTitle("首页")
                if !pixels.hasTitleInk(in: title) { XCTFail("The offline home title is covered or has insufficient contrast.") }
            }
        }
    }

    // Stop only this independent visit. A failed visit leaves the next one at the tab roots.
    @discardableResult
    func visit(_ name: String, _ body: () throws -> Void) -> Bool {
        do {
            try body()
            return true
        } catch {
            try? shot("failure-" + name)
            XCTFail("\(name): \(error.localizedDescription)")
            app.launch()
            return false
        }
    }

    func matches(_ query: XCUIElementQuery, _ fragments: [String]) -> XCUIElement {
        fragments.reduce(query) { $0.matching(NSPredicate(format: "label CONTAINS %@", $1)) }.firstMatch
    }

    func label(_ fragments: String...) -> XCUIElement { matches(app.descendants(matching: .any), fragments) }
    func row(_ fragments: String...) -> XCUIElement { matches(app.buttons, fragments) }
    func button(_ name: String) -> XCUIElement { app.buttons[name].firstMatch }
    var tabs: XCUIElement { app.tabBars.firstMatch }
    var input: XCUIElement { app.descendants(matching: .any)["messageBody"].firstMatch }
    var search: XCUIElement { app.searchFields.firstMatch }
    var list: XCUIElement {
        // The Chinese keyboard's row of candidates is a collection as well, and can come first.
        let collection = app.collectionViews.allElementsBoundByIndex.first { ($0.current?.frame.height ?? 0) > 100 }
            ?? app.collectionViews.firstMatch
        return collection.exists ? collection : app.tables.firstMatch
    }

    /// The list can start with the filter in use and, with two cards, a legend. Neither is a conversation.
    private var rowsAboveConversations: Int {
        ["messages.filter", "card.legend"].map { list.cells.containing(.any, identifier: $0).count }.reduce(0, +)
    }

    var conversationRows: Int { list.cells.count - rowsAboveConversations }

    var firstConversation: XCUIElement { list.cells.element(boundBy: rowsAboveConversations) }

    /// The rows above the tab bar, the legend included.
    var rowPlaces: [CGRect] {
        let bottom = tabControlsTop
        return list.cells.allElementsBoundByIndex.compactMap { $0.current?.frame }.filter { !$0.isEmpty && $0.maxY < bottom }
    }

    func onScreen(_ e: XCUIElement) -> Bool {
        guard let frame = e.current?.frame else { return false }
        return !frame.isEmpty && frame.intersects(app.frame)
    }

    func visible(_ e: XCUIElement) -> Bool { onScreen(e) && e.exists && e.isHittable }

    func frame(of element: XCUIElement, named name: String) throws -> CGRect {
        guard let frame = element.current?.frame, !frame.isEmpty else {
            throw WalkIssue("Could not measure \(name) on the current page.")
        }
        return frame
    }

    // On floating tab bars the container also includes transparent space above the controls.
    var tabControlsTop: CGFloat {
        let bounds = app.frame
        guard tabs.exists else { return bounds.maxY }
        return tabs.buttons.allElementsBoundByIndex.compactMap { $0.current?.frame }
            .filter { !$0.isEmpty && $0.minY > bounds.midY && $0.intersects(bounds) }
            .map(\.minY).min() ?? bounds.maxY
    }

    func fullyAboveTabs(_ element: XCUIElement) -> Bool {
        guard let rect = element.current?.frame, !rect.isEmpty else { return false }
        return rect.minY >= app.frame.minY && rect.maxY <= tabControlsTop
    }

    /// Check the native bar, not a matching tab label or a list heading. Read it before dragging.
    @discardableResult
    func rootTitle(_ title: String, aboveSearch: Bool = false) throws -> CGRect {
        try settlePage()
        guard let rect = navigationTitleFrame(title) else { throw WalkIssue("Missing navigation title: " + title) }
        let screen = app.frame
        guard rect.minX >= screen.minX, rect.minX <= screen.minX + 32,
              rect.maxX <= screen.maxX, rect.minY < screen.midY else {
            throw WalkIssue("\(title) is not a leading navigation title: \(rect).")
        }
        if let status = app.statusBars.firstMatch.current?.frame, !status.isEmpty,
           rect.minY < status.maxY - 2 || rect.minY > status.maxY + 24 {
            throw WalkIssue("\(title) does not sit directly below the status bar: \(rect), status bar \(status).")
        }
        if environment("WALK_PART") == "light", rect.height < 30 {
            throw WalkIssue("\(title) is only \(rect.height) pt high in light mode.")
        }
        if aboveSearch {
            guard visible(search), let field = search.current?.frame, rect.maxY <= field.minY + 1 else {
                throw WalkIssue("The leading 短信 title must be above a visible native search field on entry.")
            }
        }
        print("WALK-ROOT \(title) frame=\(rect)")
        return rect
    }

    func centeredTitle(_ title: String) throws {
        try settlePage()
        guard let rect = navigationTitleFrame(title), abs(rect.midX - app.frame.midX) <= 8,
              environment("WALK_PART") != "light" || rect.height < 30 else {
            throw WalkIssue("Expected a small centered navigation title on " + title + ".")
        }
    }

    private func navigationTitleFrame(_ title: String) -> CGRect? {
        let bar = app.navigationBars.firstMatch
        if let frame = bar.staticTexts[title].firstMatch.current?.frame, !frame.isEmpty { return frame }
        guard let bounds = bar.current?.frame else { return nil }
        return app.staticTexts.matching(NSPredicate(format: "label == %@", title)).allElementsBoundByIndex
            .compactMap { $0.current?.frame }.first { !$0.isEmpty && bounds.contains(CGPoint(x: $0.midX, y: $0.midY)) }
    }

    @discardableResult
    func homeHeading(_ status: String) throws -> CGRect {
        let rect = try rootTitle(status)
        // AX exposes the complete label even when only an ellipsis was drawn.
        // Estimate the single-line typographic width from the actual title height.
        let font = UIFont.boldSystemFont(ofSize: 32)
        let width = (status as NSString).size(withAttributes: [.font: font]).width * rect.height / font.lineHeight
        if rect.width + 3 < width * 0.90 { throw WalkIssue("The title frame is too narrow for its text: \(rect).") }
        return rect
    }

    func copyFeedback(expected: String) throws {
        // The toast deliberately passes touches through to the page underneath.
        XCTAssertNoThrow(try wait("The 已拷贝 confirmation did not appear.") { onScreen(app.staticTexts["已拷贝"].firstMatch) })
        guard try control("pasteboard") == Data(expected.utf8) else {
            throw WalkIssue("The simulator pasteboard did not contain the displayed code.")
        }
    }

    // Poll using a monotonic deadline, including the time spent resolving XCUI queries.
    func eventually(_ message: @autoclosure () -> String, until deadline: TimeInterval, _ condition: () -> Bool) throws {
        repeat {
            if condition(), ProcessInfo.processInfo.systemUptime <= deadline { return }
            RunLoop.current.run(until: Date(timeIntervalSinceNow: 0.10))
        } while ProcessInfo.processInfo.systemUptime < deadline
        throw WalkIssue(message())
    }

    func wait(_ message: @autoclosure () -> String, seconds: TimeInterval = 6, _ condition: () -> Bool) throws {
        try eventually(message(), until: now + seconds, condition)
    }

    var now: TimeInterval { ProcessInfo.processInfo.systemUptime }

    @discardableResult
    func see(_ e: XCUIElement, _ name: String, seconds: TimeInterval = 6) throws -> XCUIElement {
        try wait("Expected \(name) to be visible.", seconds: seconds) { visible(e) }
        return e
    }

    func tap(_ e: XCUIElement, _ name: String) throws {
        try see(e, name)
        guard e.current?.isEnabled == true else { throw WalkIssue("\(name) was disabled.") }
        e.tap()
    }

    func tapSwitch(_ element: XCUIElement, _ name: String) throws {
        try see(element, name)
        // A tall row counts as hittable while its middle, where the thumb is, is still under the navigation bar.
        for _ in 0..<3 where (element.current?.frame.midY ?? .infinity) < navigationBottom + 20 { swipe(up: false) }
        guard let info = element.current, info.isEnabled, !info.frame.isEmpty else {
            throw WalkIssue("The \(name) switch is unavailable.")
        }
        // A SwiftUI List exposes a full-width labelled switch; its thumb is at the trailing edge.
        let inset = min(info.frame.width / 2, 24)
        element.coordinate(withNormalizedOffset: CGVector(dx: 1, dy: 0.5))
            .withOffset(CGVector(dx: -inset, dy: 0)).tap()
    }

    func tap(_ name: String) throws { try tap(button(name), name) }

    func tabButton(_ name: String) -> XCUIElement {
        tabs.buttons.matching(NSPredicate(format: "identifier == %@ OR label BEGINSWITH %@", name, name)).firstMatch
    }

    func tab(_ name: String) throws {
        try tap(tabButton(name), "the \(name) tab")
    }

    /// The leftmost one, as the title of a thread is a button too.
    func back() throws {
        let buttons = app.navigationBars.buttons
        let left = buttons.allElementsBoundByIndex.filter(visible).min {
            ($0.current?.frame.minX ?? .infinity) < ($1.current?.frame.minX ?? .infinity)
        }
        try tap(left ?? buttons.firstMatch, "the back button")
    }

    private var navigationBottom: CGFloat {
        let screen = app.frame
        return app.navigationBars.allElementsBoundByIndex.compactMap { $0.current?.frame }
            .filter { screen.intersects($0) && $0.maxY < screen.midY }.map(\.maxY).max() ?? screen.minY
    }

    func swipe(up: Bool) {
        // A departing SwiftUI list can still exist when the destination first appears.
        // Bind gestures to the app window so that transition cannot invalidate a coordinate.
        let screen = app.frame
        let keyboard = app.keyboards.firstMatch.current?.frame
        let navBottom = navigationBottom
        let bottom = min(keyboard.flatMap { screen.intersects($0) ? $0.minY : nil } ?? screen.maxY, tabControlsTop)
        let height = max(1, bottom - navBottom)
        let origin = app.coordinate(withNormalizedOffset: .zero)
        // In the compose Form, the leading gutter also avoids the multiline editor's own scrolling.
        let x = screen.width * (app.navigationBars["写短信"].exists ? 0.03 : 0.53)
        let a = origin.withOffset(CGVector(dx: x, dy: navBottom - screen.minY + height * (up ? 0.78 : 0.24)))
        let b = origin.withOffset(CGVector(dx: x, dy: navBottom - screen.minY + height * (up ? 0.24 : 0.78)))
        a.press(forDuration: 0.06, thenDragTo: b, withVelocity: .slow, thenHoldForDuration: 0.12)
    }

    // Accessibility frames can exist outside the viewport of a lazy List.
    func reveal(_ e: XCUIElement, _ name: String, up: Bool = true, pages: Int = 14) throws {
        if !e.exists { _ = e.waitForExistence(timeout: 1) }
        for i in 0...pages {
            if visible(e) { return }
            guard i < pages else { break }
            var forward = up
            if let frame = e.current?.frame, !frame.isEmpty {
                if frame.maxY <= app.frame.minY + 80 { forward = false }
                if frame.minY >= app.frame.maxY - 80 { forward = true }
            }
            swipe(up: forward)
        }
        throw WalkIssue("Could not find \(name) while scrolling.")
    }

    func openRow(_ e: XCUIElement, _ name: String) throws {
        try reveal(e, name)
        try tap(e, name)
    }

    func enter(_ text: String, in field: XCUIElement, named name: String, paste: Bool = false) throws {
        try tap(field, name)
        if paste {
            try control("paste", json: ["text": text])
            // A real edit-menu action also works with the recipient's phone keypad.
            field.press(forDuration: 1)
            let paste = app.descendants(matching: .any).matching(NSPredicate(
                format: "label IN %@", ["粘贴", "Paste"])).firstMatch
            if singleCardWalk && app.alerts.firstMatch.exists {
                // The edit menu, like the keypad, sits outside the rename alert.
                try wait("The edit menu did not offer Paste in " + name + ".") { onScreen(paste) }
                let rect = try frame(of: paste, named: "Paste")
                let screen = app.frame
                app.coordinate(withNormalizedOffset: .zero)
                    .withOffset(CGVector(dx: rect.midX - screen.minX, dy: rect.midY - screen.minY)).tap()
            } else if paste.waitForExistence(timeout: 2), paste.exists && paste.isHittable {
                paste.tap()
            } else {
                field.typeKey("v", modifierFlags: .command)
            }
            try wait("The pasted text did not appear in \(name).") {
                if field.stringValue?.contains(text) == true { return true }
                let choices = NSPredicate(format: "label IN %@", ["允许粘贴", "Allow Paste"])
                for host in [app, springboard] {
                    let allow = host.alerts.buttons.matching(choices).firstMatch
                    if allow.exists && allow.isHittable { allow.tap(); break }
                }
                return false
            }
        } else {
            field.typeText(text)
        }
    }

    func findMessages(_ text: String) throws {
        try enter(text, in: search, named: "message search", paste: true)
    }

    func connected(pairingScreenshot: Bool = false) throws {
        app.launch()
        // A fresh ID identifies each run. Ignore stale tabs until their old token gets a 401.
        let host = environment("WALK_RUN")
        if UserDefaults.standard.string(forKey: "walkHost") != host {
            try see(label(pairingTitle), "the pairing page after launch", seconds: 25)
            if pairingScreenshot || singleCardWalk {
                do { try capturePage("pairing") }
                catch { XCTFail("Pairing screenshot: \(error.localizedDescription)") }
            }
            guard let url = URL(string: environment("PAIR_LINK")), url.scheme == "phonehandoff" else {
                throw WalkIssue("The runner did not receive its pairing link.")
            }
            app.open(url)
            try wait("Pairing did not reach the home tab.", seconds: 25) {
                let confirm = springboard.alerts.buttons.matching(NSPredicate(format: "label IN %@", ["打开", "Open"])).firstMatch
                if confirm.exists { confirm.tap() }
                return tabButton("首页").exists
            }
            UserDefaults.standard.set(host, forKey: "walkHost")
        }
        try see(row("主号"), "the synced primary card on Home", seconds: 20)
    }

    @discardableResult
    func post(_ url: URL, json: [String: String]? = nil, host: Bool = false) throws -> Data {
        var request = URLRequest(url: url, timeoutInterval: url.lastPathComponent.hasPrefix("appearance-") ? 85 : (host ? 50 : 5))
        request.httpMethod = "POST"
        if host { request.setValue(environment("WALK_KEY"), forHTTPHeaderField: "X-Walk-Key") }
        if let json {
            request.httpBody = try JSONEncoder().encode(json)
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        }
        let response = LoopbackResponse()
        let task = URLSession.shared.dataTask(with: request) { data, reply, error in
            let status = (reply as? HTTPURLResponse)?.statusCode
            let result: Result<Data, WalkIssue>
            if error == nil, let status, (200..<300).contains(status) {
                result = .success(data ?? Data())
            } else {
                let reason = host && status != nil ? data.flatMap { String(data: $0, encoding: .utf8) } : nil
                result = .failure(WalkIssue(reason ?? "Loopback request for \(url.lastPathComponent) failed."))
            }
            response.outcome.withLock { $0 = result }
        }
        task.resume()
        defer { task.cancel() }
        try wait("The loopback request did not finish.", seconds: request.timeoutInterval + 3) {
            response.outcome.withLock { $0 != nil }
        }
        return try response.outcome.withLock { try $0!.get() }
    }

    @discardableResult
    func control(_ action: String, json: [String: String]? = nil) throws -> Data {
        guard let url = URL(string: environment("WALK_CONTROL")), url.host == "127.0.0.1" else {
            throw WalkIssue("Missing host control address.")
        }
        return try post(url.appendingPathComponent(action), json: json, host: true)
    }

    func modem(_ action: String, card: String = "sim0", _ json: [String: String]? = nil) throws {
        let url = URL(string: "http://127.0.0.1:9192/devices/\(card)/\(action)")!
        try post(url, json: json)
    }

    // Capture vertically overflowing forms without duplicating the last viewport.
    // Use cell geometry, not timestamps or signal text that can change while standing still.
    func capturePage(_ name: String) throws {
        let maxScrolls = 120
        try shot(name)
        // Take one snapshot per viewport. Lazy cells from a previous snapshot may disappear.
        struct Item {
            let text: String
            let frame: CGRect
        }
        func signature() throws -> [Item] {
            let screen = try app.snapshot()
            func items(_ node: any XCUIElementSnapshot) -> [Item] {
                guard !node.frame.isEmpty, node.frame.intersects(screen.frame) else { return [] }
                switch node.elementType {
                case .navigationBar, .tabBar, .statusBar, .keyboard: return []
                case .staticText:
                    return [Item(text: node.label, frame: node.frame)]
                case .cell:
                    let label = node.label.isEmpty ? node.children.first(where: { !$0.label.isEmpty })?.label : node.label
                    return [Item(text: label ?? node.identifier, frame: node.frame)]
                default:
                    return node.children.flatMap(items)
                }
            }
            return items(screen)
        }
        var before = try signature()
        for page in 1...maxScrolls {
            swipe(up: true)
            let after = try signature()
            if before.count == after.count && zip(before, after).allSatisfy({ a, b in
                a.text == b.text && abs(a.frame.minY - b.frame.minY) <= 3 && abs(a.frame.height - b.frame.height) <= 3
            }) { return }
            try shot("\(name)-\(page + 1)")
            before = after
        }
        throw WalkIssue("The bottom of \(name) was not reached within \(maxScrolls) scrolls.")
    }
}

private nonisolated final class LoopbackResponse: Sendable {
    let outcome = Mutex<Result<Data, WalkIssue>?>(nil)
}

@MainActor extension XCUIElement {
    var current: (any XCUIElementSnapshot)? {
        guard exists else { return nil }
        return try? snapshot()
    }

    var stringValue: String? { current?.value as? String }
}
