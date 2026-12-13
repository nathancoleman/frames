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

    /// A launch argument or environment value wins and is remembered in the app group, so tapping
    /// the icon later (and the share extension) keeps using it. Pass `production` to forget it.
    private static var debugOverride: URL? {
        let shared = UserDefaults(suiteName: appGroup)
        let given = [
            ProcessInfo.processInfo.environment[overrideKey],
            UserDefaults.standard.volatileDomain(forName: UserDefaults.argumentDomain)[overrideKey] as? String,
        ].compactMap { $0 }.first { !$0.isEmpty }
        if let given {
            if given == "production" {
                shared?.removeObject(forKey: overrideKey)
                return nil
            }
            if let url = URL(string: given) {
                shared?.set(given, forKey: overrideKey)
                return url
            }
        }
        return shared?.string(forKey: overrideKey).flatMap(URL.init(string:))
    }
    #endif
}
