import Foundation

public func goTime(_ s: String) -> Date? {
    guard !s.hasPrefix("0001-") else { return nil }
    let format = Date.ISO8601FormatStyle(includingFractionalSeconds: s.contains("."))
    return s.wholeMatch(of: format)?.output
}

private extension KeyedDecodingContainer {
    func required<T: Decodable>(_ key: Key) throws -> T {
        try decode(T.self, forKey: key)
    }

    func optional<T: Decodable>(_ key: Key) throws -> T? {
        try decodeIfPresent(T.self, forKey: key)
    }

    func value<T: Decodable>(_ key: Key, default fallback: T) throws -> T {
        try decodeIfPresent(T.self, forKey: key) ?? fallback
    }

    func date(_ key: Key) throws -> Date {
        let text = try decode(String.self, forKey: key)
        guard let date = goTime(text) else {
            throw DecodingError.dataCorruptedError(forKey: key, in: self, debugDescription: "Invalid date")
        }
        return date
    }

    func optionalDate(_ key: Key) throws -> Date? {
        try decodeIfPresent(String.self, forKey: key).flatMap(goTime)
    }
}

public struct Status: Decodable, Sendable, Equatable {
    public let devices: [Card]

    private enum CodingKeys: CodingKey {
        case devices
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        let rows = try fields.decodeIfPresent(Rows<Card>.self, forKey: .devices)?.elements ?? []
        devices = rows.filter { !$0.id.isEmpty }
    }
}

public struct Card: Decodable, Sendable, Equatable, Identifiable {
    public let id: String
    public let name: String
    public let model: String
    public let imei: String
    public let enabled: Bool
    public let online: Bool
    public let connected: Bool
    public let smsReady: Bool
    public let lastError: String
    public let lastSeen: Date?
    public let lastSync: Date?
    public let unread: Int
    public let identity: CardIdentity
    public let health: CardHealth
    public let modem: CardModem
    public let calls: [LiveCall]
    public let assistant: AssistantLive
    /// Which way its calls go; nil from a server that doesn't say.
    public let voice: CardVoice?

    private enum CodingKeys: CodingKey {
        case id, name, model, imei, enabled, online, connected
        case smsReady, lastError, lastSeen, lastSync, unread, identity, health
        case modem, calls, assistant, voice
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        id = try fields.required(.id)
        name = try fields.value(.name, default: "")
        model = try fields.value(.model, default: "")
        imei = try fields.value(.imei, default: "")
        enabled = try fields.value(.enabled, default: false)
        online = try fields.value(.online, default: false)
        connected = try fields.value(.connected, default: false)
        smsReady = try fields.value(.smsReady, default: false)
        lastError = try fields.value(.lastError, default: "")
        lastSeen = try fields.optionalDate(.lastSeen)
        lastSync = try fields.optionalDate(.lastSync)
        unread = try fields.value(.unread, default: 0)
        identity = try fields.value(.identity, default: CardIdentity())
        health = try fields.value(.health, default: CardHealth())
        modem = try fields.value(.modem, default: CardModem())
        calls = try fields.value(.calls, default: [])
        assistant = try fields.value(.assistant, default: AssistantLive())
        voice = try fields.value(.voice, default: nil)
    }
}

public struct RedialProgress: Decodable, Sendable, Equatable {
    public let attempt: Int
    public let nextAt: Date?

    private enum CodingKeys: CodingKey { case attempt, nextAt }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        attempt = try fields.required(.attempt)
        nextAt = try fields.optionalDate(.nextAt)
    }
}

public struct CallQueue: Decodable, Sendable, Equatable {
    public let state: String
    public let presses: Int
    public let lastKey: String?
    public let canReplay: Bool?
    public let greeting: String?

    public var needsOwner: Bool { state != "starting" && state != "waiting" }

    public var title: String {
        switch state {
        case "starting": "正在交给 AI…"
        case "waiting": "AI 正在帮你排队"
        case "human": "可能已接通人工客服，请接手"
        default: "AI 没法继续等了，请接手"
        }
    }
}

public struct LiveCall: Decodable, Sendable, Equatable, Identifiable {
    public let id: Int, incoming: Bool, state: String, number: String
    public let generation: String, operation: String?
    public let silent: Bool?
    public let startedAt: Date?, answeredAt: Date?, recordId: Int
    public let name: String?, nameSource: String?, avatar: String?
    public let codec: String?, rate: Int?
    public let redial: RedialProgress?
    public let queue: CallQueue?
    public let queueFeatures: Bool?
    public let queueRevision: Int
    /// The class 0 SMS (闪信) that came with the call.
    public let flash: [FlashText]
    /// How its voice gets through, from a gateway that tells.
    public let quality: CallQuality?

    private enum CodingKeys: CodingKey {
        case generation, operation, silent, id, incoming, state, number, startedAt, answeredAt, recordId, name, nameSource, avatar
        case codec, rate, redial, queue, queueFeatures, queueRevision, flash, quality
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        id = try fields.required(.id)
        generation = try fields.value(.generation, default: "")
        operation = try fields.optional(.operation)
        silent = try fields.optional(.silent)
        incoming = try fields.required(.incoming)
        state = try fields.required(.state)
        number = try fields.required(.number)
        startedAt = try fields.optionalDate(.startedAt)
        answeredAt = try fields.optionalDate(.answeredAt)
        recordId = try fields.required(.recordId)
        name = try fields.optional(.name)
        nameSource = try fields.optional(.nameSource)
        avatar = try fields.optional(.avatar)
        codec = try fields.optional(.codec)
        rate = try fields.optional(.rate)
        redial = try fields.optional(.redial)
        queue = try fields.optional(.queue)
        queueFeatures = try fields.optional(.queueFeatures)
        queueRevision = try fields.value(.queueRevision, default: 0)
        flash = try fields.value(.flash, default: [])
        quality = try? fields.decodeIfPresent(CallQuality.self, forKey: .quality) // never worth losing the call for
    }

    var connected: Bool { answeredAt != nil || state == "active" || state == "held" }
}

public struct AssistantLive: Decodable, Sendable, Equatable {
    public private(set) var answerAt: Date?
    public private(set) var active = false, recordId = 0, phase = "", error = ""
    public private(set) var lines: [TranscriptLine] = []

    fileprivate init() {}

    private enum CodingKeys: CodingKey { case answerAt, active, recordId, phase, error, lines }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        answerAt = try fields.optionalDate(.answerAt)
        active = try fields.value(.active, default: false)
        recordId = try fields.value(.recordId, default: 0)
        phase = try fields.value(.phase, default: "")
        error = try fields.value(.error, default: "")
        lines = try fields.value(.lines, default: [])
    }
}

public struct CardIdentity: Decodable, Sendable, Equatable {
    public private(set) var number: String = ""
    public private(set) var imei: String = ""
    public private(set) var imsi: String = ""
    public private(set) var iccid: String = ""
    public private(set) var smsc: String = ""

    fileprivate init() {}

    private enum CodingKeys: CodingKey {
        case number, imei, imsi, iccid, smsc
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        number = try fields.value(.number, default: number)
        imei = try fields.value(.imei, default: imei)
        imsi = try fields.value(.imsi, default: imsi)
        iccid = try fields.value(.iccid, default: iccid)
        smsc = try fields.value(.smsc, default: smsc)
    }
}

public struct CardHealth: Decodable, Sendable, Equatable {
    public private(set) var level: String = ""
    public private(set) var summary: String = ""
    public private(set) var suspended: Bool = false
    public private(set) var pingFailures: Int = 0

    fileprivate init() {}

    private enum CodingKeys: CodingKey {
        case level, summary, suspended, pingFailures
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        level = try fields.value(.level, default: level)
        summary = try fields.value(.summary, default: summary)
        suspended = try fields.value(.suspended, default: suspended)
        pingFailures = try fields.value(.pingFailures, default: pingFailures)
    }
}

public struct CardModem: Decodable, Sendable, Equatable {
    public private(set) var sim: String = ""
    public private(set) var functionality: Int = 0
    public private(set) var registered: Bool = false
    public private(set) var `operator`: String = ""
    public private(set) var accessTech: String = ""
    public private(set) var band: String = ""
    public private(set) var csq: Int = 0
    public private(set) var signalDbm: Int = 0
    public private(set) var cell: SignalCell = SignalCell()

    fileprivate init() {}

    private enum CodingKeys: CodingKey {
        case sim, functionality, registered, `operator`, accessTech, band, csq
        case signalDbm, cell
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        sim = try fields.value(.sim, default: sim)
        functionality = try fields.value(.functionality, default: functionality)
        registered = try fields.value(.registered, default: registered)
        `operator` = try fields.value(.operator, default: `operator`)
        accessTech = try fields.value(.accessTech, default: accessTech)
        band = try fields.value(.band, default: band)
        csq = try fields.value(.csq, default: csq)
        signalDbm = try fields.value(.signalDbm, default: signalDbm)
        cell = try fields.value(.cell, default: cell)
    }
}

public struct SignalCell: Decodable, Sendable, Equatable {
    public private(set) var valid: Bool = false
    public private(set) var rsrp: Int = 0

    fileprivate init() {}

    private enum CodingKeys: CodingKey {
        case valid, rsrp
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        valid = try fields.value(.valid, default: valid)
        rsrp = try fields.value(.rsrp, default: rsrp)
    }
}

public struct MMSPart: Decodable, Sendable, Equatable, Identifiable {
    public let id: Int
    public let contentType: String
    public let name: String?
    public let size: Int
    public let text: String?
    public let url: String

    public var isImage: Bool { contentType.hasPrefix("image/") }
}

public struct Message: Decodable, Sendable, Equatable, Identifiable {
    public let id: Int
    public let deviceId: String
    public let peer: String
    public let direction: String
    public let sentAt: Date
    public let receivedAt: Date?
    public let sender: String
    public let body: String
    public let read: Bool
    public let kind: String
    public let category: String
    public let status: String?
    public let error: String?
    public let name: String?
    public let nameSource: String?
    public let avatar: String?
    public let code: String?
    public let complete: Bool
    public let binary: Bool
    public let mmsState: String?
    public let mmsError: String?
    public let mmsSize: Int?
    public let mmsExpiry: Date?
    public let mmsClass: String?
    public let mmsParts: [MMSPart]

    private enum CodingKeys: CodingKey {
        case id, deviceId, peer, direction, sentAt, receivedAt, sender
        case body, read, kind, category, status, error, name
        case nameSource, avatar, code, complete, binary
        case mmsState, mmsError, mmsSize, mmsExpiry, mmsClass, mmsParts
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        id = try fields.required(.id)
        deviceId = try fields.required(.deviceId)
        peer = try fields.required(.peer)
        direction = try fields.required(.direction)
        sentAt = try fields.date(.sentAt)
        receivedAt = try fields.optionalDate(.receivedAt)
        sender = try fields.value(.sender, default: "")
        body = try fields.value(.body, default: "")
        read = try fields.value(.read, default: false)
        kind = try fields.value(.kind, default: "")
        category = try fields.value(.category, default: "")
        status = try fields.optional(.status)
        error = try fields.optional(.error)
        name = try fields.optional(.name)
        nameSource = try fields.optional(.nameSource)
        avatar = try fields.optional(.avatar)
        code = try fields.optional(.code)
        complete = try fields.value(.complete, default: true)
        binary = try fields.value(.binary, default: false)
        mmsState = try fields.optional(.mmsState)
        mmsError = try fields.optional(.mmsError)
        mmsSize = try fields.optional(.mmsSize)
        mmsExpiry = try fields.optionalDate(.mmsExpiry)
        mmsClass = try fields.optional(.mmsClass)
        mmsParts = try fields.decodeIfPresent(Rows<MMSPart>.self, forKey: .mmsParts)?.elements ?? []
    }
}

public struct CallRecord: Decodable, Sendable, Equatable, Identifiable {
    public let id: Int
    public let deviceId: String
    public let peer: String
    public let number: String
    public let direction: String
    public let startedAt: Date
    public let answeredAt: Date?
    public let endedAt: Date?
    public let durationSec: Int
    public let seen: Bool
    public let handledBy: String
    public let status: String
    public let hasRecording: Bool
    public let name: String?
    public let nameSource: String?
    public let avatar: String?
    public let summary: CallSummary?
    public let transcript: [TranscriptLine]?
    /// What the call's voice came in, "EVS" at 32000 Hz: no codec on a
    /// module's call, neither on one that was not answered or is older.
    public let codec: String?
    public let rate: Int?

    private enum CodingKeys: CodingKey {
        case id, deviceId, peer, number, direction, startedAt, answeredAt
        case endedAt, durationSec, seen, handledBy, status, hasRecording, name
        case nameSource, avatar, summary, transcript, codec, rate
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        id = try fields.required(.id)
        deviceId = try fields.required(.deviceId)
        peer = try fields.value(.peer, default: "")
        number = try fields.required(.number)
        direction = try fields.required(.direction)
        startedAt = try fields.date(.startedAt)
        answeredAt = try fields.optionalDate(.answeredAt)
        endedAt = try fields.optionalDate(.endedAt)
        durationSec = try fields.value(.durationSec, default: 0)
        seen = try fields.value(.seen, default: false)
        handledBy = try fields.value(.handledBy, default: "")
        status = try fields.value(.status, default: "")
        hasRecording = try fields.value(.hasRecording, default: false)
        name = try fields.optional(.name)
        nameSource = try fields.optional(.nameSource)
        avatar = try fields.optional(.avatar)
        summary = try fields.optional(.summary)
        transcript = try fields.decodeIfPresent(Rows<TranscriptLine>.self, forKey: .transcript)?.elements
        codec = try fields.optional(.codec)
        rate = try fields.optional(.rate)
    }
}

public struct CallSummary: Decodable, Sendable, Equatable {
    public let caller: String?
    public let purpose: String?
    public let urgency: String?
    public let callback: String?
    public let category: String?
    public let brief: String?
    public let error: String?
}

public struct TranscriptLine: Decodable, Sendable, Equatable {
    public let role: String
    public let text: String
    public let final: Bool?
    public let at: Date

    private enum CodingKeys: CodingKey {
        case role, text, final, at
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        role = try fields.value(.role, default: "")
        text = try fields.value(.text, default: "")
        final = try fields.optional(.final)
        at = try fields.date(.at)
    }
}

public struct Callback: Decodable, Sendable, Equatable, Identifiable {
    public let call: CallRecord
    public let reason: String
    public let callback: String
    public let urgency: String

    public var id: Int { call.id }
    public var deviceId: String { call.deviceId }
    public var peer: String { call.peer }
    public var number: String { call.number }
    public var direction: String { call.direction }
    public var status: String { call.status }
    public var startedAt: Date { call.startedAt }
    public var answeredAt: Date? { call.answeredAt }
    public var endedAt: Date? { call.endedAt }
    public var durationSec: Int { call.durationSec }
    public var seen: Bool { call.seen }
    public var handledBy: String { call.handledBy }
    public var hasRecording: Bool { call.hasRecording }
    public var summary: CallSummary? { call.summary }
    public var transcript: [TranscriptLine]? { call.transcript }
    public var name: String? { call.name }
    public var nameSource: String? { call.nameSource }
    public var avatar: String? { call.avatar }

    private enum CodingKeys: CodingKey { case reason, callback, urgency }

    public init(from decoder: Decoder) throws {
        call = try CallRecord(from: decoder)
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        reason = try fields.value(.reason, default: "")
        callback = try fields.value(.callback, default: "")
        urgency = try fields.value(.urgency, default: "")
    }
}

public struct Forwarding: Decodable, Sendable, Equatable {
    public let reason: Int
    public let name: String
    public let enabled: Bool
    public let number: String

    private enum CodingKeys: CodingKey {
        case reason, name, enabled, number
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        reason = try fields.required(.reason)
        name = try fields.value(.name, default: "")
        enabled = try fields.value(.enabled, default: false)
        number = try fields.value(.number, default: "")
    }
}

public struct AssistantSettings: Decodable, Sendable, Equatable {
    public let enabled: Bool
    public let ringDelaySec: Int
    public let greeting: String
    public let instructions: String
    public let ownerName: String
    public let maxDurationSec: Int
    public let speechRate: Double
    public let style: String
    public let discloseAI: Bool
    public let dailyLimit: Int
    public let perCallerMax: Int
    public let maxTurns: Int
    public let record: String
    public let keepDays: Int
    public let problem: String

    public var setupProblem: String {
        switch problem {
        case "请先在“短信分类”里填写百炼的 Base URL（OpenAI 兼容接口），或在这里填写实时接口地址":
            "AI 代接还缺少服务地址"
        case "还没有 API Key：在这里填写，或在“短信分类”里配置",
             // An older gateway.
             "还没有 API Key：在这里填写，或在“智能分类”里配置":
            "AI 代接还缺少服务密钥"
        default: problem
        }
    }

    private enum CodingKeys: CodingKey {
        case enabled, ringDelaySec, greeting, instructions, ownerName, maxDurationSec, speechRate
        case style, discloseAI, dailyLimit, perCallerMax, maxTurns, record, keepDays
        case problem
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        enabled = try fields.value(.enabled, default: false)
        ringDelaySec = try fields.value(.ringDelaySec, default: 0)
        greeting = try fields.value(.greeting, default: "")
        instructions = try fields.value(.instructions, default: "")
        ownerName = try fields.value(.ownerName, default: "")
        maxDurationSec = try fields.value(.maxDurationSec, default: 0)
        speechRate = try fields.value(.speechRate, default: 0)
        style = try fields.value(.style, default: "")
        discloseAI = try fields.value(.discloseAI, default: false)
        dailyLimit = try fields.value(.dailyLimit, default: 0)
        perCallerMax = try fields.value(.perCallerMax, default: 0)
        maxTurns = try fields.value(.maxTurns, default: 0)
        record = try fields.value(.record, default: "")
        let days = try fields.value(.keepDays, default: 90)
        keepDays = days == 0 ? 90 : days
        problem = try fields.value(.problem, default: "")
    }
}

/// Bark's settings on the server, which also keep the app's ringtones.
public struct BarkSettings: Decodable, Sendable, Equatable {
    public let enabled: Bool, hasKey: Bool
    public internal(set) var callSound: String
    public internal(set) var smsSound: String
    public let sounds: [String]

    /// Bark still pushes too, besides the app.
    public var stillPushes: Bool { enabled && hasKey }

    private enum CodingKeys: CodingKey { case enabled, hasKey, callSound, smsSound, sounds }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        enabled = try fields.value(.enabled, default: false)
        hasKey = try fields.value(.hasKey, default: false)
        callSound = try fields.value(.callSound, default: "multiwayinvitation")
        smsSound = try fields.value(.smsSound, default: "")
        sounds = try fields.value(.sounds, default: [])
    }
}

public struct LogEvent: Decodable, Sendable, Equatable, Identifiable {
    public let id: Int
    public let at: Date
    public let level: String
    public let text: String

    /// Translate the gateway's connection notice while preserving its source and other events.
    public var displayText: String {
        guard let start = text.range(of: "已连接模组（"),
              start.lowerBound == text.startIndex || text[..<start.lowerBound].hasSuffix("】"),
              let end = text[start.upperBound...].firstIndex(of: "）") else { return text }
        let source = String(text[..<start.lowerBound])
        let rest = text[text.index(after: end)...]
        if rest.isEmpty { return source + "卡已连接" }
        if rest.hasPrefix("，短信功能就绪，存储位置 ") { return source + "卡已连接，可以收短信" }
        return source + "卡已连接" + rest
    }

    private enum CodingKeys: CodingKey {
        case id, at, level, text
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        id = try fields.required(.id)
        at = try fields.date(.at)
        level = try fields.value(.level, default: "")
        text = try fields.value(.text, default: "")
    }
}

/// Which way a card's calls go and whether they can come in.
public struct CardVoice: Decodable, Sendable, Equatable {
    public enum State: String, Sendable { case ok, starting, switching, down, off }

    /// The chosen line; nil while the server doesn't know it.
    public let line: VoiceLine?
    /// The line in use; the module's while the host's could not start.
    public let using: VoiceLine?
    public let state: State
    /// Why it isn't as it should be; empty when all is well.
    public let detail: String
    /// Calls cannot come in since.
    public let since: Date?
    /// Choosing the same line again may help.
    public let canRetry: Bool
    /// Why the line can't be switched now; empty when it can.
    public let blocked: String

    private enum CodingKeys: CodingKey { case line, using, state, detail, since, retry, blocked }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        line = VoiceLine(rawValue: try fields.value(.line, default: ""))
        using = VoiceLine(rawValue: try fields.value(.using, default: "")) ?? line
        let retry: Bool = try fields.value(.retry, default: false)
        canRetry = retry && line != nil
        blocked = try fields.value(.blocked, default: "")
        // A state this version doesn't know must not keep the owner from dialing.
        state = State(rawValue: try fields.value(.state, default: "")) ?? .ok
        detail = try fields.value(.detail, default: "")
        since = try fields.optionalDate(.since)
    }

    /// In a word, beside the line.
    public var label: String {
        switch state {
        case .ok: using == line ? (detail.isEmpty ? "正常" : "可能接不到电话") : "暂走模组"
        case .starting: "准备中"
        case .switching: "切换中"
        case .down: "接不到电话"
        case .off: "已关闭"
        }
    }
}
