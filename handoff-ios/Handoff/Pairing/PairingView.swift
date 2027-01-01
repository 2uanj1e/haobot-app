import AVFoundation
import CoreTransferable
import SwiftUI
import VisionKit

private struct PastedLink: Transferable {
    let url: URL?

    nonisolated static var transferRepresentation: some TransferRepresentation {
        ProxyRepresentation(importing: { (url: URL) in Self(url: url) })
        ProxyRepresentation(importing: { (text: String) in
            Self(url: URL(string: text.trimmingCharacters(in: .whitespacesAndNewlines)))
        })
    }
}

struct PairingView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.openURL) private var openURL
    @Environment(\.dynamicTypeSize) private var typeSize
    @State private var scanning = false
    @State private var requestingCamera = false
    @State private var cameraDenied = false

    var inSheet = false

    private static let title = "连上家里的号码托管"
    private static let steps = [
        "在电脑上打开号码托管的网页",
        "点「设置 → 通用 → 手机 App」里的「添加手机」",
        "扫屏幕上的二维码"
    ]

    var body: some View {
        Group {
            // Scanned already: the steps would look like starting over.
            if inSheet && model.isPairing {
                ProgressView("正在连接…").frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                instructions
            }
        }
        .navigationTitle(typeSize.isAccessibilitySize && !inSheet ? "" : Self.title)
        .navigationBarTitleDisplayMode(inSheet || typeSize.isAccessibilitySize ? .inline : .large)
        .fullScreenCover(isPresented: $scanning) {
            NavigationStack {
                ScannerView { code in
                    guard scanning else { return }
                    scanning = false
                    model.pair(code.flatMap { URL(string: $0) })
                } unavailable: {
                    guard scanning else { return }
                    scanning = false
                    cameraUnavailable()
                }
                .ignoresSafeArea()
                .toolbar {
                    ToolbarItem(placement: .cancellationAction) {
                        Button("取消") { scanning = false }
                    }
                }
            }
        }
    }

    private var instructions: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 20) {
                if typeSize.isAccessibilitySize && !inSheet {
                    Text(Self.title)
                        .font(.largeTitle.bold())
                        .accessibilityAddTraits(.isHeader)
                }
                if let notice = model.session.notice { Text(notice) }
                ForEach(Array(Self.steps.enumerated()), id: \.offset) { index, step in
                    HStack(alignment: .firstTextBaseline, spacing: 10) {
                        Text("\(index + 1).").monospacedDigit().foregroundStyle(.secondary)
                        Text(step)
                    }
                    .accessibilityElement(children: .combine)
                }
                VStack(alignment: .leading, spacing: 12) {
                    if DataScannerViewController.isSupported {
                        Button {
                            Task { await openScanner() }
                        } label: {
                            Group {
                                if model.isPairing || requestingCamera {
                                    ProgressView()
                                } else {
                                    Label("扫二维码", systemImage: "qrcode.viewfinder")
                                }
                            }
                            .frame(maxWidth: .infinity)
                        }
                        .buttonStyle(.borderedProminent)
                        .controlSize(.large)
                        .disabled(model.isPairing || requestingCamera)
                    } else if model.isPairing {
                        ProgressView().frame(maxWidth: .infinity)
                    }

                    // The web page gives no link to copy, so this is only for a phone that can't scan.
                    if !DataScannerViewController.isSupported {
                        let layout = typeSize.isAccessibilitySize
                            ? AnyLayout(VStackLayout(alignment: .leading))
                            : AnyLayout(HStackLayout())
                        layout {
                            Text("已有配对链接？").accessibilityHidden(true)
                            PasteButton(payloadType: PastedLink.self) { links in
                                model.pair(links.first?.url)
                            }
                            .labelStyle(.titleAndIcon)
                            .controlSize(.large)
                            .accessibilityLabel("粘贴配对链接")
                            .disabled(model.isPairing)
                        }
                    }

                    if let error = model.pairingError {
                        Text(error)
                            .font(.callout)
                            .foregroundStyle(.red)
                    }
                    if cameraDenied {
                        Button("没有相机权限，去 iPhone 设置里打开") {
                            if let settings = URL(string: UIApplication.openSettingsURLString) { openURL(settings) }
                        }
                    }
                }
            }
            .font(.body)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding()
        }
    }

    private func openScanner() async {
        guard !requestingCamera && !model.isPairing else { return }
        requestingCamera = true
        defer { requestingCamera = false }
        cameraDenied = false
        model.pairingError = nil
        let status = AVCaptureDevice.authorizationStatus(for: .video)
        if status == .notDetermined {
            _ = await AVCaptureDevice.requestAccess(for: .video)
        }
        guard AVCaptureDevice.authorizationStatus(for: .video) == .authorized,
              DataScannerViewController.isAvailable else {
            cameraUnavailable()
            return
        }
        if !model.isPairing { scanning = true }
    }

    private func cameraUnavailable() {
        let status = AVCaptureDevice.authorizationStatus(for: .video)
        cameraDenied = status == .denied || status == .restricted
        model.pairingError = cameraDenied ? nil
            : "相机暂时用不了。在这台手机的浏览器里做前两步，再点「在这台手机上打开」"
    }
}
