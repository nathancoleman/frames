import Foundation

// Types and client for the frame's HTTP API (docs/api.md). The frame side is
// frame/core/src/com/nathancoleman/frames/core/Frame.java.

struct FrameInfo: Codable, Equatable, Sendable {
    struct Screen: Codable, Hashable, Sendable {
        var width: Int
        var height: Int
    }

    var id: String
    var name: String
    var apiVersion: Int
    var version: String
    var model: String
    var screen: Screen
    var mode: String
    var paired: Bool
}

struct PairResponse: Codable, Sendable {
    var token: String
    var frame: FrameInfo
}

struct FrameStatus: Codable, Equatable, Sendable {
    var mode: String
    var ssid: String?
    var pendingSsid: String?
    var lastError: String?
    var hotspot: String?
    var currentPhotoId: String?
    var awake: Bool?
    var photoCount: Int?
}

struct WifiNetwork: Codable, Identifiable, Hashable, Sendable {
    var ssid: String
    var signal: Int
    var secure: Bool
    var id: String { ssid }
}

struct FramePhoto: Codable, Identifiable, Hashable, Sendable {
    var id: String
    var width: Int
    var height: Int
    var addedAt: Int64
    var bytes: Int64
}

struct FrameSettings: Codable, Equatable, Sendable {
    var name: String
    var intervalSeconds: Int
    var shuffle: Bool
    var fit: String
    var sleepStart: String?
    var sleepEnd: String?

    // Writes nil sleep times as JSON null so the frame clears them.
    func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(name, forKey: .name)
        try c.encode(intervalSeconds, forKey: .intervalSeconds)
        try c.encode(shuffle, forKey: .shuffle)
        try c.encode(fit, forKey: .fit)
        try c.encode(sleepStart, forKey: .sleepStart)
        try c.encode(sleepEnd, forKey: .sleepEnd)
    }
}

enum DisplayAction: String, Sendable {
    case next, previous, show, sleep, wake
}

struct FrameError: LocalizedError, Equatable {
    var status: Int
    var message: String
    var errorDescription: String? { message }

    static let unreachable = FrameError(status: 0, message: "Can't reach the frame. Is it on and on the same Wi-Fi?")
}

/// Talks to one frame at one address.
struct FrameClient: Sendable {
    /// Android's tethering address; the frame serves setup here while its hotspot is on.
    static let hotspotBaseURL = URL(string: "http://192.168.43.1:8080")!

    var baseURL: URL
    var token: String?
    var timeout: TimeInterval = 15

    init(baseURL: URL, token: String? = nil) {
        self.baseURL = baseURL
        self.token = token
    }

    init(host: String, port: Int, token: String? = nil) {
        let h = host.contains(":") ? "[\(host)]" : host
        self.init(baseURL: URL(string: "http://\(h):\(port)")!, token: token)
    }

    private static let session: URLSession = {
        let c = URLSessionConfiguration.ephemeral
        c.waitsForConnectivity = false
        c.timeoutIntervalForRequest = 15
        c.timeoutIntervalForResource = 120
        return URLSession(configuration: c)
    }()

    func info() async throws -> FrameInfo {
        try await get("/api/info")
    }

    func pair(code: String, deviceName: String) async throws -> PairResponse {
        try await send("POST", "/api/pair", json: ["code": code, "deviceName": deviceName])
    }

    func status() async throws -> FrameStatus {
        try await get("/api/status")
    }

    func networks() async throws -> [WifiNetwork] {
        struct R: Decodable { var networks: [WifiNetwork] }
        let r: R = try await get("/api/wifi/networks")
        return r.networks
    }

    func joinWifi(ssid: String, password: String) async throws -> FrameStatus {
        try await send("POST", "/api/wifi", json: ["ssid": ssid, "password": password])
    }

    func photos() async throws -> [FramePhoto] {
        struct R: Decodable { var photos: [FramePhoto] }
        let r: R = try await get("/api/photos")
        return r.photos
    }

    /// Uploads a JPEG. `id` makes retries safe; `show` puts it on screen right away.
    func upload(jpeg: Data, id: String, show: Bool) async throws -> FramePhoto {
        var req = request("POST", "/api/photos" + (show ? "?show=1" : ""))
        req.setValue("image/jpeg", forHTTPHeaderField: "Content-Type")
        req.setValue(id, forHTTPHeaderField: "X-Photo-Id")
        req.timeoutInterval = 60
        let (data, res) = try await perform(req, body: jpeg)
        return try decode(data, res)
    }

    func thumbnail(id: String) async throws -> Data {
        let (data, res) = try await perform(request("GET", "/api/photos/\(id)/thumb"), body: nil)
        try check(data, res)
        return data
    }

    func delete(photoID: String) async throws {
        let (data, res) = try await perform(request("DELETE", "/api/photos/\(photoID)"), body: nil)
        try check(data, res)
    }

    func reorder(_ ids: [String]) async throws {
        let body = try JSONSerialization.data(withJSONObject: ["ids": ids])
        var req = request("PUT", "/api/photos/order")
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        let (data, res) = try await perform(req, body: body)
        try check(data, res)
    }

    func settings() async throws -> FrameSettings {
        try await get("/api/settings")
    }

    func update(_ settings: FrameSettings) async throws -> FrameSettings {
        var req = request("PATCH", "/api/settings")
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        let (data, res) = try await perform(req, body: try JSONEncoder().encode(settings))
        return try decode(data, res)
    }

    func display(_ action: DisplayAction, photoID: String? = nil) async throws {
        var body: [String: String] = ["action": action.rawValue]
        if let photoID { body["photoId"] = photoID }
        let _: [String: AnyCodable] = try await send("POST", "/api/display", json: body)
    }

    // MARK: - Plumbing

    private func request(_ method: String, _ path: String) -> URLRequest {
        var req = URLRequest(url: URL(string: path, relativeTo: baseURL)!)
        req.httpMethod = method
        req.timeoutInterval = timeout
        if let token { req.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization") }
        return req
    }

    private func get<T: Decodable>(_ path: String) async throws -> T {
        let (data, res) = try await perform(request("GET", path), body: nil)
        return try decode(data, res)
    }

    private func send<T: Decodable>(_ method: String, _ path: String, json: [String: String]) async throws -> T {
        var req = request(method, path)
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        let (data, res) = try await perform(req, body: try JSONSerialization.data(withJSONObject: json))
        return try decode(data, res)
    }

    private func perform(_ req: URLRequest, body: Data?) async throws -> (Data, HTTPURLResponse) {
        do {
            let (data, res): (Data, URLResponse)
            if let body {
                (data, res) = try await Self.session.upload(for: req, from: body)
            } else {
                (data, res) = try await Self.session.data(for: req)
            }
            guard let http = res as? HTTPURLResponse else { throw FrameError.unreachable }
            return (data, http)
        } catch let e as FrameError {
            throw e
        } catch is CancellationError {
            throw CancellationError()
        } catch let e as URLError where e.code == .cancelled {
            throw CancellationError()
        } catch {
            throw FrameError.unreachable
        }
    }

    private func check(_ data: Data, _ res: HTTPURLResponse) throws {
        guard (200..<300).contains(res.statusCode) else {
            struct E: Decodable { var error: String }
            let message = (try? JSONDecoder().decode(E.self, from: data))?.error ?? "The frame answered \(res.statusCode)."
            throw FrameError(status: res.statusCode, message: message)
        }
    }

    private func decode<T: Decodable>(_ data: Data, _ res: HTTPURLResponse) throws -> T {
        try check(data, res)
        do {
            return try JSONDecoder().decode(T.self, from: data)
        } catch {
            throw FrameError(status: res.statusCode, message: "The frame sent something this app doesn't understand. Update both?")
        }
    }
}

/// Decodes any JSON value; used where the response body is ignored.
struct AnyCodable: Decodable {
    init(from decoder: Decoder) throws {
        let c = try decoder.singleValueContainer()
        if c.decodeNil() { return }
        if (try? c.decode(Bool.self)) != nil { return }
        if (try? c.decode(Double.self)) != nil { return }
        if (try? c.decode(String.self)) != nil { return }
        if (try? c.decode([AnyCodable].self)) != nil { return }
        _ = try c.decode([String: AnyCodable].self)
    }
}
