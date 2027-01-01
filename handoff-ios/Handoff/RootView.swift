import HandoffKit
import SwiftUI

struct RootView: View {
    @Binding var recentNumber: String?
    @State private var model: AppModel?
    @State private var pendingURL: URL?

    var body: some View {
        Group {
            if let model {
                AppShell(model: model)
                    .environment(model)
                    .onChange(of: model.callCenter == nil ? nil : recentNumber, initial: true) { _, number in
                        guard let number else { return }
                        recentNumber = nil
                        model.prefillDialPad(number)
                    }
            } else {
                ProgressView()
            }
        }
        .onAppear {
            // Prewarming can run App.init before first unlock, when the Keychain is unavailable.
            guard model == nil else { return }
            let model = AppModel()
            self.model = model
            if let url = pendingURL {
                pendingURL = nil
                model.open(url)
            }
        }
        .onOpenURL { url in
            if let model { model.open(url) } else { pendingURL = url }
        }
    }
}

private struct AppShell: View {
    @Environment(\.scenePhase) private var scenePhase
    @Bindable var model: AppModel

    var body: some View {
        Group {
            if let library = model.session.library {
                // Above the tabs, not over their navigation bars. The stack stays when
                // the banner goes: another container would rebuild the tabs.
                VStack(spacing: 0) {
                    if model.callPage == nil, let center = model.callCenter { CallBanner(center: center) }
                    tabs(library)
                }
                .accessibilityHidden(model.callPage != nil)
            } else {
                NavigationStack { PairingView() }
            }
        }
        .onChange(of: model.session.library.map(ObjectIdentifier.init), initial: true) {
            model.updateLive(scenePhase: scenePhase)
        }
        .onChange(of: scenePhase) {
            model.updateLive(scenePhase: scenePhase)
        }
        .onChange(of: model.callCenter?.notice) {
            if let text = model.callCenter?.notice { model.report(text) }
        }
        .fullScreenCover(isPresented: Binding(
            get: { model.callPage != nil && !model.showsComposer && !model.showsPairing },
            set: { if !$0 { model.callPage = nil } }
        )) {
            if let library = model.session.library, let center = model.callCenter, let voice = model.voice {
                CallCover(library: library, center: center, voice: voice)
                    .interactiveDismissDisabled()
                    .modifier(MicrophoneAlert(insideCall: true))
            }
        }
        .modifier(MicrophoneAlert(insideCall: false))
        .task(id: scenePhase) {
            if scenePhase == .active { await model.run { try await model.contacts.refresh() } }
        }
        .alert("改连 \(model.replacement?.server.host() ?? "")？", isPresented: Binding(
            get: { model.replacement != nil },
            set: { if !$0 { model.replacement = nil } }
        ), presenting: model.replacement) { replacement in
            Button("改连", role: .destructive) { model.pair(replacement) }
            Button("取消", role: .cancel) {}
        } message: { _ in
            Text("手机上存的短信和通话记录会删掉，原来家里的还在")
        }
        .sheet(isPresented: $model.showsPairing) {
            NavigationStack {
                PairingView(inSheet: true)
                    .toolbar {
                        ToolbarItem(placement: .cancellationAction) {
                            Button("取消") { model.showsPairing = false }.disabled(model.isPairing)
                        }
                    }
            }
            .interactiveDismissDisabled(model.isPairing)
        }
    }

    // Observe the phase inside the existing full-screen presentation. Switching
    // from the keypad to connecting does not change the cover's Boolean binding.
    private struct CallCover: View {
        @Environment(AppModel.self) private var model
        @Environment(\.dynamicTypeSize) private var typeSize
        let library: Library
        let center: CallCenter
        let voice: VoiceEngine

        var body: some View {
            page
                .safeAreaInset(edge: .top, spacing: 0) { CallBanner(center: center, insideCall: true) }
                .modifier(PageFeedback(offline: offlineText))
                // A call that ends empties the page before the cover is gone.
                .background(Color(uiColor: .systemGroupedBackground).ignoresSafeArea())
        }

        /// Why the call's buttons are grey.
        private var offlineText: String? {
            switch center.phase {
            case .ringing: return "连不上家里，现在接不了"
            case .connecting, .active:
                // These can still be given up.
                let pending = center.redialing || center.answering || center.continuingRedial
                return pending ? "连不上家里，正在重连" : "连不上家里，暂时挂不了"
            case .assistant: return "连不上家里，现在接不过来，也挂不了"
            default:
                if case .dial = model.callPage { return "连不上家里，现在打不了电话" }
                return nil
            }
        }

        /// Between two attempts, laid out like the call before and after it.
        private var redialPage: some View {
            VStack(spacing: 0) {
                CallScroll(alignment: .top, bounces: false) {
                    VStack(spacing: 20) {
                        if let next = center.continuedRedial {
                            CallIdentity(cardID: next.cardID, number: next.number, call: nil)
                        }
                        ProgressView("正在重拨…")
                    }
                    .padding(.top, 52) // as far down as below the call page's chevron
                }
                PhoneControlButton(title: "停止重拨", icon: "phone.down.fill", color: Color(.systemRed)) {
                    center.cancelContinuedRedial()
                }
                .padding(.horizontal, 24)
                .padding(.top, 12)
                .padding(.bottom, typeSize.isAccessibilitySize ? 12 : 34)
                .fixedSize(horizontal: false, vertical: true)
            }
            .background(Color(uiColor: .systemGroupedBackground).ignoresSafeArea())
        }

        @ViewBuilder private var page: some View {
            switch center.phase {
            case let .ringing(cardID, call, date, silent):
                IncomingCallView(center: center, cardID: cardID, call: call, aiAt: date, silent: silent)
            case let .connecting(cardID, number):
                InCallView(center: center, voice: voice, cardID: cardID, number: number, call: nil)
            case let .active(cardID, call):
                InCallView(center: center, voice: voice, cardID: cardID, number: call.number, call: call)
            case let .assistant(cardID, call, ai):
                AssistantCallView(center: center, voice: voice, cardID: cardID, call: call, ai: ai)
                    .id(call.recordId)
            case .ended where center.continuingRedial, .idle where center.continuingRedial:
                redialPage
            case let .ended(message) where model.callPage == .assistant:
                Text(model.endMessage(message))
                    .font(.title2.weight(.semibold))
                    .multilineTextAlignment(.center)
                    .padding()
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(Color(uiColor: .systemGroupedBackground))
            case .elsewhere:
                // Nothing to show, and no way to close it.
                Color.clear.onAppear { model.callPage = nil }
            default:
                if case let .dial(number, cardID) = model.callPage {
                    DialPadView(library: library, number: number, cardID: cardID)
                        .id(model.dialPadID)
                } else {
                    Color.clear // or the background above has no size
                }
            }
        }
    }

    @ViewBuilder private func threadPage(_ route: MessageRoute, _ library: Library) -> some View {
        if let drafts = model.drafts {
            ThreadView(composer: drafts.thread(route.conversation), library: library, route: route)
                .id(route)
        }
    }

    private func tabs(_ library: Library) -> some View {
        TabView(selection: $model.tab) {
            Tab("首页", systemImage: "house.fill", value: .home) {
                NavigationStack(path: $model.homePath) {
                    HomeView(library: library)
                        .navigationDestination(for: HomeRoute.self) { route in
                            switch route {
                            case .thread(let route): threadPage(route, library)
                            case .call(let id): CallDetailView(library: library, id: id).id(id)
                            }
                        }
                }
                .id(ObjectIdentifier(library))
            }
            Tab("短信", systemImage: "message.fill", value: .messages) {
                NavigationStack(path: $model.messagesPath) {
                    MessagesView(library: library)
                        .navigationDestination(for: MessageRoute.self) { threadPage($0, library) }
                }
                .id(ObjectIdentifier(library))
            }
            .badge(library.messages.count { $0.direction == "in" && !$0.read })
            Tab("通话", systemImage: "phone.fill", value: .calls) {
                NavigationStack(path: $model.callsPath) {
                    CallsView(library: library)
                        .navigationDestination(for: Int.self) { id in
                            CallDetailView(library: library, id: id)
                                .id(id)
                        }
                }
                .id(ObjectIdentifier(library))
            }
            .badge(library.calls.count(where: \.isUnseenMissedCall))
            Tab("SIM 卡", systemImage: "simcard.fill", value: .cards) {
                if let api = model.session.api {
                    CardsView(library: library, api: api)
                        .id(ObjectIdentifier(library))
                }
            }
            Tab("设置", systemImage: "gearshape.fill", value: .settings) {
                if let api = model.session.api {
                    SettingsView(api: api)
                        .id(ObjectIdentifier(library))
                }
            }
        }
    }
}

/// Without the microphone no call works. Whichever is in front shows the way
/// out: the call's page or the tabs.
private struct MicrophoneAlert: ViewModifier {
    @Environment(AppModel.self) private var model
    @Environment(\.openURL) private var openURL
    let insideCall: Bool

    func body(content: Content) -> some View {
        content.alert("打电话要用麦克风", isPresented: Binding(
            get: { model.asksForMicrophone && insideCall == (model.callPage != nil) },
            set: { if !$0 { model.asksForMicrophone = false } }
        )) {
            Button("打开设置") {
                if let url = URL(string: UIApplication.openSettingsURLString) { openURL(url) }
            }
            Button("取消", role: .cancel) {}
        }
    }
}
