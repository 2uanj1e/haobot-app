import Foundation
@testable import HandoffKit
import Testing

private let queueChinese = Locale(identifier: "zh-Hans-CN")
private let queueEnglish = Locale(identifier: "en-US")

@Test func queueIntentDirectEvidenceNeedsNoModel() async {
    for line in [
        "目前所有人工坐席均忙，请您耐心等待。",
        "客服人员繁忙，请稍候。",
        "您前面还有三位来电人正在排队，请耐心等候。",
        "预计等待时间为五分钟。",
        "请勿挂机，等待人工客服接听。",
        "请耐心等待，我们将按来电顺序接听您的电话。",
        "我们将按照顺序为您服务，请勿挂机。",
        "当前坐席全忙，我们将按来电先后顺序为您接听，请不要挂机。",
        "所有坐席均忙，我们将按呼入顺序为您接听。", "您的来电将按接入顺序为您接听，请耐心等待。",
        "我们将按您来电的先后次序接听。", "按排队顺序接听，继续等待请按1。",
        "如需继续等待，请按 １。",
        "为保持您的排队位置，请按星号键。",
        "All of our representatives are currently assisting other callers.",
        "Your estimated wait time is eight minutes.",
        "There are three callers ahead of you.",
        "Your call will be answered in the order it was received.",
        "您前方还有五位客户在排队，请耐心等待。", "当前排队人数为五人，请耐心等待。",
        "您排在第五位，请耐心等待。", "正在排队中，请不要挂机。",
        "Please hold for the next available agent.",
        "To remain on hold, please press pound.",
        "Press 1 to continue waiting."
    ] {
        let result = await QueueIntent.suggestsWaiting(line, locale: queueChinese) { _, _ in
            Issue.record("Scheduled a model request for an explicit announcement")
            return nil
        }
        #expect(result, "\(line)")
    }
}

@Test func queueIntentOrdinaryAndUnsafeSpeechNeedsNoModel() async {
    for line in [
        "", "你等我一下，我去拿东西。", "你好，我到了。", "我们在排队吃饭。", "人工服务可以办什么业务呢？", "我想咨询人工客服",
        "请问有什么可以帮您？我刚才在排队。", "我在等人工客服接听。",
        "他说目前所有人工坐席均忙。", "语音提示说，继续等待请按一。",
        "前方路口左转就到了。", "不用排队，直接过来就行。", "目前排队人数较多，请稍后再拨。",
        "您无需继续等待，请按1。", "如不愿继续等待，请按1。", "如需继续等待不用按键。",
        "转人工请按1，我们将按来电先后顺序为您接听。", "请按1或按2，按顺序接听。",
        "所有座席均忙，请稍后再拨。", "如需转人工客服，请按 0。",
        "继续等待请按一，预约回电请按二。", "如需继续等待请按1，退出请按2。",
        "请输入您的身份证号码，等待人工服务。", "人工客服已经接通，工号1234。",
        "Hello, can you hear me?", "Can you wait for me?", "Your call was really nice yesterday.",
        "They said all our agents are busy.", "You are no longer on hold.",
        "If you do not want to continue waiting, press one.",
        "Please enter your PIN to remain on hold.", "Press one for accounts and press two to continue holding.",
        "Your call is already connected. How may I help you?",
        String(repeating: "a", count: 241) + " 请勿挂机"
    ] {
        let result = await QueueIntent.suggestsWaiting(line, locale: queueEnglish) { _, _ in
            Issue.record("Noncandidate reached model")
            return "1"
        }
        #expect(!result, "\(line)")
    }
}

@Test func queueIntentUsesModelOnlyForAmbiguousAnnouncements() async {
    for (line, language) in [
        ("您的来电对我们非常重要，感谢您的耐心。", queueChinese),
        ("当前咨询人数较多，请耐心等待。", queueChinese),
        ("The next available representative will be with you shortly.", queueEnglish)
    ] {
        let result = await QueueIntent.suggestsWaiting(line, locale: language) { snippet, locale in
            #expect(snippet == line)
            #expect(locale == language)
            return " 1\n"
        }
        #expect(result)
        for answer: String? in [nil, "0", "1 and more", "unknown"] {
            let hint = await QueueIntent.suggestsWaiting(line, locale: language) { _, _ in answer }
            #expect(!hint)
        }
        let error = await QueueIntent.suggestsWaiting(line, locale: language) { _, _ in throw CancellationError() }
        #expect(!error)
    }
}

@Test func queueIntentDropsResultAfterCancellation() async {
    let task = Task {
        await QueueIntent.suggestsWaiting("您的来电对我们非常重要", locale: queueChinese) { _, _ in
            withUnsafeCurrentTask { $0?.cancel() }
            return "1"
        }
    }
    #expect(await task.value == false)
}
