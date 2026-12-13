import HandoffKit
import SwiftUI

struct ForwardingSection: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    @AppStorage("lastForwardingNumber") private var lastNumber = ""
    @State private var editingReason: Int?
    @State private var draft = ""
    let store: CardStore

    private let names = ["所有来电", "占线时", "没人接时", "打不通时"]

    var body: some View {
        Section {
            if store.canAskForwarding {
                controls
            } else {
                Text("还没在你的卡上试过，试过没问题再打开").foregroundStyle(.secondary)
            }
        } header: {
            Text("来电转移")
        } footer: {
            if store.canAskForwarding {
                Text("来电转移由运营商来转。转出去的电话，运营商按呼出收费。")
                    .fixedSize(horizontal: false, vertical: true)
                    .padding(.bottom, typeSize.isAccessibilitySize ? 16 : 0)
            }
        }
        .headerProminence(.increased)
        .alert("转到哪个号码？", isPresented: Binding(
            get: { editingReason != nil }, set: { if !$0 { editingReason = nil } }
        ), presenting: editingReason) { reason in
            TextField("号码", text: $draft)
                .keyboardType(.phonePad)
                .textContentType(.telephoneNumber)
            Button("打开") {
                editingReason = nil
                guard store.canAskForwarding, let number = forwardingNumber(draft) else { return }
                lastNumber = number
                Task { await store.setForwarding(reason, on: true, number: number) }
            }
            .disabled(forwardingNumber(draft) == nil)
            Button("取消", role: .cancel) {}
        }
        .onChange(of: ObjectIdentifier(store)) { editingReason = nil }
    }

    @ViewBuilder private var controls: some View {
        switch store.forward {
        case .notAsked:
            Button("查一下现在的设置") { Task { await store.askForwarding() } }
        case .asking:
            HStack {
                ProgressView().accessibilityHidden(true)
                Text("正在问运营商，要等一会儿")
            }
            .accessibilityElement(children: .combine)
        case .failed(let reason):
            Text(verbatim: reason)
            Button("再试一次") { Task { await store.askForwarding() } }
        case .loaded(let items):
            ForEach(names.indices, id: \.self) { reason in
                if let item = items.first(where: { $0.reason == reason }) {
                    Toggle(isOn: Binding(get: { item.enabled }, set: { on in
                        if on {
                            draft = lastNumber
                            editingReason = reason
                        } else {
                            Task { await store.setForwarding(reason, on: false, number: "") }
                        }
                    })) {
                        VStack(alignment: .leading, spacing: 3) {
                            Text(names[reason])
                            if item.enabled {
                                Text("转到 \(phoneText(item.number))").font(.subheadline).foregroundStyle(.secondary)
                            }
                        }
                    }
                }
            }
        }
    }
}
