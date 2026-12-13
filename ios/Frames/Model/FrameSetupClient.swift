import Foundation

/// What a frame's setup QR code holds. A new frame shows
/// `frames://setup?id=<frameId>&ssid=<hotspot ssid>&pass=<hotspot passphrase>&key=<claimKey>`.
/// A frame that's already online but was removed from its household shows
/// `frames://setup?id=<frameId>&key=<claimKey>`: no hotspot, so the app claims it directly.
struct SetupCode: Hashable, Sendable {
    struct Hotspot: Hashable, Sendable {
        var ssid: String
        var passphrase: String
    }

    /// 16 base32 characters, kept as scanned.
    var frameId: String
    /// 26 base32 characters with no padding, kept as scanned.
    var claimKey: String
    /// Nil for a frame that's already online: skip the Wi-Fi steps.
    var hotspot: Hotspot?

    enum ParseError: LocalizedError, Equatable {
        case notASetupCode

        var errorDescription: String? {
            "That isn't a frame's setup code. Scan the code on the frame's screen."
        }
    }

    init(frameId: String, claimKey: String, hotspot: Hotspot? = nil) {
        self.frameId = frameId
        self.claimKey = claimKey
        self.hotspot = hotspot
    }

    init(frameId: String, ssid: String, passphrase: String, claimKey: String) {
        self.init(frameId: frameId, claimKey: claimKey, hotspot: Hotspot(ssid: ssid, passphrase: passphrase))
    }

    init(_ text: String) throws {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let comps = URLComponents(string: trimmed),
              comps.scheme?.lowercased() == "frames",
              comps.host?.lowercased() == "setup" else { throw ParseError.notASetupCode }
        func value(_ name: String) -> String? {
            comps.queryItems?.first { $0.name == name }?.value.flatMap { $0.isEmpty ? nil : $0 }
        }
        guard let id = value("id"), Self.isBase32(id, length: Self.frameIdLength),
              let key = value("key"), Self.isBase32(key, length: Self.claimKeyLength) else {
            throw ParseError.notASetupCode
        }
        switch (value("ssid"), value("pass")) {
        case let (ssid?, pass?): self.init(frameId: id, ssid: ssid, passphrase: pass, claimKey: key)
        case (nil, nil): self.init(frameId: id, claimKey: key)
        default: throw ParseError.notASetupCode // half a hotspot
        }
    }

    static let frameIdLength = 16
    static let claimKeyLength = 26

    /// RFC 4648 base32 (A–Z, 2–7) of exactly `length` characters, in either case, no padding.
    static func isBase32(_ s: String, length: Int) -> Bool {
        s.count == length && s.uppercased().allSatisfy { ("A"..."Z").contains($0) || ("2"..."7").contains($0) }
    }
}

struct SetupNetwork: Codable, Hashable, Identifiable, Sendable {
    var ssid: String
    var signal: Int
    var secure: Bool
    var id: String { ssid }
}

struct SetupInfo: Codable, Hashable, Sendable {
    var frameId: String
    var model: String?
    var screen: Screen?
    var mode: String?
}

struct SetupStatus: Codable, Hashable, Sendable {
    var mode: String
    var lastError: String?
}

/// The frame's own setup API, reachable only while this iPhone is on the frame's hotspot.
protocol FrameSetupClienting: Sendable {
    func info() async throws -> SetupInfo
    func networks() async throws -> [SetupNetwork]
    func sendWifi(ssid: String, password: String) async throws
    func status() async throws -> SetupStatus
}

/// Talks to a frame at `http://192.168.43.1:8080` over its hotspot (docs/api.md, section 3).
struct FrameSetupClient: FrameSetupClienting {
    static let hotspotURL = URL(string: "http://192.168.43.1:8080")!

    /// In DEBUG builds `FRAMES_SETUP` points setup at a dev frame instead (the Simulator can't
    /// join hotspots).
    static var defaultBaseURL: URL {
        #if DEBUG
        let env = ProcessInfo.processInfo.environment["FRAMES_SETUP"] ?? UserDefaults.standard.string(forKey: "FRAMES_SETUP")
        if let env, let url = URL(string: env) { return url }
        #endif
        return hotspotURL
    }

    var baseURL: URL = Self.defaultBaseURL
    var claimKey: String
    var session: URLSession = Self.session

    private static let session: URLSession = {
        let config = URLSessionConfiguration.ephemeral
        config.timeoutIntervalForRequest = 5
        config.waitsForConnectivity = false
        return URLSession(configuration: config)
    }()

    func info() async throws -> SetupInfo {
        try JSON.decoder.decode(SetupInfo.self, from: try await send("GET", "/setup/v1/info"))
    }

    func networks() async throws -> [SetupNetwork] {
        struct Out: Decodable { var networks: [SetupNetwork] }
        return try JSON.decoder.decode(Out.self, from: try await send("GET", "/setup/v1/networks")).networks
    }

    func sendWifi(ssid: String, password: String) async throws {
        struct Body: Encodable { var ssid: String; var password: String }
        _ = try await send("POST", "/setup/v1/wifi", body: try JSON.encoder.encode(Body(ssid: ssid, password: password)))
    }

    func status() async throws -> SetupStatus {
        try JSON.decoder.decode(SetupStatus.self, from: try await send("GET", "/setup/v1/status"))
    }

    func request(_ method: String, _ path: String, body: Data? = nil) -> URLRequest {
        var req = URLRequest(url: baseURL.appendingPathComponent(path))
        req.httpMethod = method
        req.setValue(claimKey, forHTTPHeaderField: "X-Claim-Key")
        if let body {
            req.httpBody = body
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        }
        return req
    }

    private func send(_ method: String, _ path: String, body: Data? = nil) async throws -> Data {
        let (data, response) = try await session.data(for: request(method, path, body: body))
        guard let http = response as? HTTPURLResponse else { throw APIError.invalidResponse }
        guard (200..<300).contains(http.statusCode) else {
            struct ErrorBody: Decodable { var error: String }
            throw APIError.status(http.statusCode, (try? JSONDecoder().decode(ErrorBody.self, from: data))?.error)
        }
        return data
    }
}
