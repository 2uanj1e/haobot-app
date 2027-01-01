import HandoffKit
import SwiftUI

struct AvatarView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.displayScale) private var displayScale
    let name: String
    let path: String?
    private static let rowSize: CGFloat = 46
    var size = AvatarView.rowSize

    private struct Request: Equatable {
        let library: ObjectIdentifier?
        let path: String?
    }
    @State private var loaded: (request: Request, image: UIImage)?

    var body: some View {
        let request = Request(library: model.session.library.map(ObjectIdentifier.init), path: path)
        ZStack {
            if let loaded, loaded.request == request {
                let image = Image(uiImage: loaded.image).resizable()
                if path?.hasPrefix("/api/contacts/") == true {
                    image.scaledToFill()
                } else {
                    image.scaledToFit()
                        .frame(width: size, height: size)
                        .background(.white, in: Circle())
                        .overlay { Circle().strokeBorder(.black.opacity(0.18), lineWidth: 1 / displayScale) }
                }
            } else {
                Circle().fill(Color(uiColor: .systemGray))
                Group {
                    // The 未 of 未知号码 is no initial.
                    if let initial = name.first, !isNumber, name != phoneText("") {
                        Text(String(initial)).fontWeight(.semibold)
                    } else {
                        Image(systemName: "person.fill")
                    }
                }
                .font(.title3)
                .dynamicTypeSize(...DynamicTypeSize.xxxLarge)
                .foregroundStyle(.white)
                .scaleEffect(size / Self.rowSize)
            }
        }
        .frame(width: size, height: size)
        .clipShape(Circle())
        .accessibilityHidden(true)
        .task(id: request) {
            loaded = nil
            if let path, !path.isEmpty, let image = await model.avatar(path: path), !Task.isCancelled {
                loaded = (request, image)
            }
        }
    }

    private var isNumber: Bool {
        name.contains { $0.isNumber } && name.allSatisfy { $0.isNumber || $0.isWhitespace || "+()-".contains($0) }
    }
}
