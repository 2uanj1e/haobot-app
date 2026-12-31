// Runs inside the simulator for walk.py: puts its standard input on the clipboard, as another app would.
import UIKit

UIPasteboard.general.string = String(decoding: FileHandle.standardInput.readDataToEndOfFile(), as: UTF8.self)
// The system fetches the text from this process a moment later.
RunLoop.current.run(until: Date(timeIntervalSinceNow: 0.5))
