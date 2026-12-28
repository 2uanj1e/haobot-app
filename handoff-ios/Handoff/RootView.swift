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
                tabs(library)
                    .safeAreaInset(edge: .top, spacing: 0) {
                        if model.callPage == nil, let center = model.callCenter { CallBanner(center: center) }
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
            if let text = model.callCenter?.notice { model.showToast(text) }
        }
        .fullScreenCover(isPresented: Binding(
            get: { model.callPage != nil && !model.showsComposer && !model.showsPairing },
            set: { if !$0 { model.callPage = nil } }
        )) {
            if let library = model.session.library, let center = model.callCenter, let voice = model.voice {
                CallCover(library: library, center: center, voice: voice)
                    .safeAreaInset(edge: .top, spacing: 0) { CallBanner(center: center, insideCall: true) }
                    .modifier(PageFeedback())
                    .interactiveDismissDisabled()
            }
        }
        .task(id: scenePhase) {
            if scenePhase == .active { await model.run { try await model.contacts.refresh() } }
        }
        .alert("换成连接 \(model.replacement?.server.host() ?? "")？", isPresented: Binding(
            get: { model.replacement != nil },
            set: { if !$0 { model.replacement = nil } }
        ), presenting: model.replacement) { replacement in
            Button("换", role: .destructive) { model.pair(replacement) }
            Button("取消", role: .cancel) {}
        } message: { _ in
            Text("手机上存的短信和通话记录会先删掉")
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
        let library: Library
        let center: CallCenter
        let voice: VoiceEngine

        var body: some View {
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
                VStack(spacing: 18) {
                    ProgressView("正在确认上一通已挂断…")
                    Button("停止重拨", role: .destructive) { center.cancelContinuedRedial() }
                        .buttonStyle(.bordered)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(Color(uiColor: .systemGroupedBackground).ignoresSafeArea())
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
                }
            }
        }
    }

    private func tabs(_ library: Library) -> some View {
        TabView(selection: $model.tab) {
            Tab("首页", systemImage: "house.fill", value: .home) {
                NavigationStack { HomeView(library: library).modifier(PageFeedback()) }
            }
            Tab("短信", systemImage: "message.fill", value: .messages) {
                NavigationStack(path: $model.messagesPath) {
                    MessagesView(library: library)
                        .navigationDestination(for: MessageRoute.self) { route in
                            if let drafts = model.drafts {
                                ThreadView(composer: drafts.thread(route.conversation), library: library, route: route)
                                    .id(route)
                            }
                        }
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
                    SettingsView(api: api, library: library)
                        .id(ObjectIdentifier(library))
                }
            }
        }
    }
}
