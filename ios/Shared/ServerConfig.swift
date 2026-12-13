import Foundation

enum ServerConfig {
    static let appGroup = "group.com.nathancoleman.frames"
    static let production = URL(string: "https://frames.nathancoleman.dev")!

    /// The server to talk to. In DEBUG builds `FRAMES_SERVER` overrides it, as an environment
    /// variable or a launch argument (`-FRAMES_SERVER http://localhost:8090`). The app copies the
    /// override into the app group so the share extension follows it.
    static var baseURL: URL {
        #if DEBUG
        if let url = debugOverride { return url }
        #endif
        return production
    }

    #if DEBUG
    private static let overrideKey = "FRAMES_SERVER"

    private static var debugOverride: URL? {
        let shared = UserDefaults(suiteName: appGroup)
        let candidates = [
            ProcessInfo.processInfo.environment[overrideKey],
            UserDefaults.standard.string(forKey: overrideKey),
        ]
        if let value = candidates.compactMap({ $0 }).first(where: { !$0.isEmpty }), let url = URL(string: value) {
            shared?.set(value, forKey: overrideKey)
            return url
        }
        if Bundle.main.bundlePath.hasSuffix(".appex"), let value = shared?.string(forKey: overrideKey) {
            return URL(string: value)
        }
        shared?.removeObject(forKey: overrideKey)
        return nil
    }
    #endif
}
