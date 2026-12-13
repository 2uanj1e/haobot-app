import SwiftUI
import VisionKit

struct ScannerView: UIViewControllerRepresentable {
    let onCode: (String?) -> Void
    let unavailable: () -> Void

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    func makeUIViewController(context: Context) -> DataScannerViewController {
        let scanner = DataScannerViewController(recognizedDataTypes: [.barcode(symbologies: [.qr])])
        let coordinator = context.coordinator
        scanner.delegate = coordinator
        Task {
            guard !coordinator.finished else { return }
            do { try scanner.startScanning() } catch { coordinator.fail(scanner) }
        }
        return scanner
    }

    func updateUIViewController(_ scanner: DataScannerViewController, context: Context) {}

    static func dismantleUIViewController(_ scanner: DataScannerViewController, coordinator: Coordinator) {
        coordinator.finished = true
        scanner.stopScanning()
    }

    final class Coordinator: DataScannerViewControllerDelegate {
        let view: ScannerView
        var finished = false

        init(_ view: ScannerView) { self.view = view }

        func dataScanner(_ scanner: DataScannerViewController, didAdd addedItems: [RecognizedItem],
                         allItems: [RecognizedItem]) {
            guard !finished, case .barcode(let code) = addedItems.first else { return }
            finished = true
            scanner.stopScanning()
            view.onCode(code.payloadStringValue)
        }

        func dataScanner(_ scanner: DataScannerViewController,
                         becameUnavailableWithError error: DataScannerViewController.ScanningUnavailable) {
            fail(scanner)
        }

        func fail(_ scanner: DataScannerViewController) {
            guard !finished else { return }
            finished = true
            scanner.stopScanning()
            view.unavailable()
        }
    }
}
