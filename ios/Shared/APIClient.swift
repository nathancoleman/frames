import Foundation

/// An error from the server or from getting to it.
enum APIError: LocalizedError, Equatable, Sendable {
    /// The server answered with a 4xx/5xx status and, usually, `{"error": "..."}`.
    case status(Int, String?)
    case notSignedIn
    case invalidResponse

    var statusCode: Int? {
        if case .status(let code, _) = self { return code }
        return nil
    }

    var errorDescription: String? {
        switch self {
        case .status(401, _): "Your session ended. Sign in again."
        case .status(_, let message?) where !message.isEmpty: message.prefix(1).uppercased() + message.dropFirst()
        case .status(let code, _) where code >= 500: "The Frames server had a problem. Try again in a minute."
        case .status(let code, _): "The Frames server said no (\(code))."
        case .notSignedIn: "Sign in to Frames first."
        case .invalidResponse: "The Frames server sent something unexpected."
        }
    }
}

/// The app's one client for the Frames server (docs/api.md, section 1). Shared by the app and the
/// share extension.
final class APIClient: Sendable {
    let baseURL: URL
    private let session: URLSession
    private let token: @Sendable () -> String?
    private let onUnauthorized: @Sendable () -> Void

    init(baseURL: URL = ServerConfig.baseURL,
         session: URLSession = .shared,
         token: @escaping @Sendable () -> String? = { Keychain.sessionToken },
         onUnauthorized: @escaping @Sendable () -> Void = {}) {
        self.baseURL = baseURL
        self.session = session
        self.token = token
        self.onUnauthorized = onUnauthorized
    }

    var isSignedIn: Bool { token() != nil }

    // MARK: Auth and devices

    func signInWithApple(identityToken: String, name: String?) async throws -> AuthResponse {
        struct Body: Encodable { var identityToken: String; var name: String? }
        return try await send("POST", "/api/auth/apple", json: Body(identityToken: identityToken, name: name), authorized: false)
    }

    func me() async throws -> Me {
        try await send("GET", "/api/me")
    }

    /// Returns the updated `Me` when the server sends it back.
    @discardableResult
    func updateNotify(_ notify: NotifySettings) async throws -> Me? {
        struct Body: Encodable { var notify: NotifySettings }
        let data = try await sendData("PATCH", "/api/me", json: Body(notify: notify))
        return try? JSON.decoder.decode(Me.self, from: data)
    }

    /// Only on a server started with `FRAMES_DEV=1`, for the Simulator.
    func devSignIn(sub: String, name: String) async throws -> AuthResponse {
        struct Body: Encodable { var sub: String; var name: String }
        return try await send("POST", "/api/auth/dev", json: Body(sub: sub, name: name), authorized: false)
    }

    func signOut() async throws {
        try await sendNoContent("POST", "/api/auth/signout")
    }

    func registerDevice(apnsToken: String, environment: String) async throws {
        struct Body: Encodable { var apnsToken: String; var environment: String }
        try await sendNoContent("POST", "/api/devices", json: Body(apnsToken: apnsToken, environment: environment))
    }

    func unregisterDevice(apnsToken: String) async throws {
        try await sendNoContent("DELETE", "/api/devices/\(escaped(apnsToken))")
    }

    // MARK: Frames

    func frames() async throws -> [Frame] {
        struct Out: Decodable { var frames: [Frame] }
        let out: Out = try await send("GET", "/api/frames")
        return out.frames
    }

    /// Every frame id, in the new order.
    func reorderFrames(_ ids: [String]) async throws {
        try await sendNoContent("PUT", "/api/frames/order", json: IDs(ids: ids))
    }

    func frame(id: String) async throws -> Frame {
        try await send("GET", "/api/frames/\(escaped(id))")
    }

    /// `404` means the frame hasn't checked in yet; the caller retries.
    func claimFrame(_ claim: ClaimRequest) async throws -> Frame {
        try await send("POST", "/api/frames/claim", json: claim, timeout: 10)
    }

    func updateFrame(id: String, _ patch: FramePatch) async throws -> Frame {
        try await send("PATCH", "/api/frames/\(escaped(id))", json: patch)
    }

    func deleteFrame(id: String) async throws {
        try await sendNoContent("DELETE", "/api/frames/\(escaped(id))")
    }

    /// Stops a frame showing one photo.
    func hidePhoto(frameId: String, photoId: String) async throws {
        struct Body: Encodable { var photoId: String }
        try await sendNoContent("POST", "/api/frames/\(escaped(frameId))/hidden", json: Body(photoId: photoId))
    }

    /// Shows every photo hidden from a frame's screen again.
    func unhidePhotos(frameId: String) async throws {
        try await sendNoContent("DELETE", "/api/frames/\(escaped(frameId))/hidden")
    }

    func sendCommand(frameId: String, action: FrameAction, photoId: String? = nil) async throws {
        struct Body: Encodable { var action: FrameAction; var photoId: String? }
        try await sendNoContent("POST", "/api/frames/\(escaped(frameId))/commands", json: Body(action: action, photoId: photoId))
    }

    func events(frameId: String, limit: Int = 20) async throws -> [FrameEvent] {
        struct Out: Decodable { var events: [FrameEvent] }
        let out: Out = try await send("GET", "/api/frames/\(escaped(frameId))/events",
                                      query: [URLQueryItem(name: "limit", value: String(limit))])
        return out.events
    }

    // MARK: Albums and photos

    func albums() async throws -> [Album] {
        struct Out: Decodable { var albums: [Album] }
        let out: Out = try await send("GET", "/api/albums")
        return out.albums
    }

    func createAlbum(name: String, kind: AlbumKind, sourceId: String? = nil) async throws -> Album {
        try await send("POST", "/api/albums", json: NewAlbum(name: name, kind: kind, sourceId: sourceId))
    }

    func renameAlbum(id: String, name: String) async throws -> Album {
        struct Body: Encodable { var name: String }
        return try await send("PATCH", "/api/albums/\(escaped(id))", json: Body(name: name))
    }

    /// `nil` goes back to the album's first photo.
    func setAlbumCover(id: String, photoId: String?) async throws -> Album {
        struct Body: Encodable {
            var coverPhotoId: String?
            func encode(to encoder: Encoder) throws {
                var c = encoder.container(keyedBy: CodingKeys.self)
                try c.encode(coverPhotoId, forKey: .coverPhotoId) // null clears it
            }
            enum CodingKeys: String, CodingKey { case coverPhotoId }
        }
        return try await send("PATCH", "/api/albums/\(escaped(id))", json: Body(coverPhotoId: photoId))
    }

    /// Every album id, in the new order.
    func reorderAlbums(_ ids: [String]) async throws {
        try await sendNoContent("PUT", "/api/albums/order", json: IDs(ids: ids))
    }

    /// Every photo id in the album, in the new order.
    func reorderPhotos(albumId: String, _ ids: [String]) async throws {
        try await sendNoContent("PUT", "/api/albums/\(escaped(albumId))/photos/order", json: IDs(ids: ids))
    }

    func deleteAlbum(id: String) async throws {
        try await sendNoContent("DELETE", "/api/albums/\(escaped(id))")
    }

    func photos(albumId: String) async throws -> [Photo] {
        struct Out: Decodable { var photos: [Photo] }
        let out: Out = try await send("GET", "/api/albums/\(escaped(albumId))/photos")
        return out.photos
    }

    /// Uploads one prepared JPEG. Sending the same `photoId` (or `sourceId` in the same album)
    /// again returns the existing photo, so retries are safe.
    func uploadPhoto(albumId: String, _ upload: PhotoUpload) async throws -> Photo {
        var query: [URLQueryItem] = []
        if let showOn = upload.showOn { query.append(URLQueryItem(name: "showOn", value: showOn)) }
        var req = try request("POST", "/api/albums/\(escaped(albumId))/photos", query: query, timeout: 120)
        req.setValue("image/jpeg", forHTTPHeaderField: "Content-Type")
        req.setValue(upload.photoId, forHTTPHeaderField: "X-Photo-Id")
        if let sourceId = upload.sourceId { req.setValue(sourceId, forHTTPHeaderField: "X-Source-Id") }
        if let takenAt = upload.takenAt { req.setValue(RFC3339.string(from: takenAt), forHTTPHeaderField: "X-Taken-At") }
        if let caption = Caption.clean(upload.caption) { req.setValue(Self.headerValue(caption), forHTTPHeaderField: "X-Caption") }
        if let location = Caption.clean(upload.location) { req.setValue(Self.headerValue(location), forHTTPHeaderField: "X-Location") }
        if let position = upload.captionPosition { req.setValue(position.rawValue, forHTTPHeaderField: "X-Caption-Position") }
        req.httpBody = upload.jpeg
        return try decode(try await perform(req))
    }

    /// Tells the server every asset now in a shared album; it deletes the photos not listed.
    /// Returns how many it removed.
    @discardableResult
    func syncAlbum(id: String, sourceIds: [String]) async throws -> Int {
        struct Body: Encodable { var sourceIds: [String] }
        struct Out: Decodable { var removed: Int? }
        let out: Out = try await send("POST", "/api/albums/\(escaped(id))/sync", json: Body(sourceIds: sourceIds))
        return out.removed ?? 0
    }

    /// Changes a photo's caption, location or caption position.
    func updatePhoto(id: String, _ patch: PhotoPatch) async throws -> Photo {
        try await send("PATCH", "/api/photos/\(escaped(id))", json: patch)
    }

    func deletePhoto(id: String) async throws {
        try await sendNoContent("DELETE", "/api/photos/\(escaped(id))")
    }

    func photoData(id: String, size: PhotoSize = .thumb) async throws -> Data {
        let req = try request("GET", "/api/photos/\(escaped(id))", query: [URLQueryItem(name: "size", value: size.rawValue)])
        return try await perform(req)
    }

    // MARK: Plumbing

    /// Percent-encoded UTF-8 for the `X-Caption` and `X-Location` headers. Only RFC 3986
    /// unreserved ASCII is left as is, so spaces become `%20` and `+` becomes `%2B`; the server
    /// decodes with Go's `url.PathUnescape`, which keeps `+` as a plus. Never form encoding.
    static func headerValue(_ text: String) -> String {
        text.addingPercentEncoding(withAllowedCharacters: headerAllowed) ?? ""
    }

    private static let headerAllowed = CharacterSet(charactersIn: "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~")

    /// Builds a request. Internal so tests can check it.
    func request(_ method: String, _ path: String, query: [URLQueryItem] = [], authorized: Bool = true,
                 timeout: TimeInterval = 30) throws -> URLRequest {
        var comps = URLComponents(url: baseURL, resolvingAgainstBaseURL: false)!
        comps.percentEncodedPath = comps.percentEncodedPath.trimmingSuffix("/") + path
        if !query.isEmpty { comps.queryItems = query }
        guard let url = comps.url else { throw APIError.invalidResponse }
        var req = URLRequest(url: url, timeoutInterval: timeout)
        req.httpMethod = method
        req.setValue("application/json", forHTTPHeaderField: "Accept")
        if authorized {
            guard let token = token() else { throw APIError.notSignedIn }
            req.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        }
        return req
    }

    private func send<Out: Decodable>(_ method: String, _ path: String, query: [URLQueryItem] = [],
                                      json body: (some Encodable)? = Optional<Empty>.none,
                                      authorized: Bool = true, timeout: TimeInterval = 30) async throws -> Out {
        var req = try request(method, path, query: query, authorized: authorized, timeout: timeout)
        if let body {
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            req.httpBody = try JSON.encoder.encode(body)
        }
        return try decode(try await perform(req))
    }

    private func sendNoContent(_ method: String, _ path: String, json body: (some Encodable)? = Optional<Empty>.none) async throws {
        _ = try await sendData(method, path, json: body)
    }

    private func sendData(_ method: String, _ path: String, json body: (some Encodable)? = Optional<Empty>.none) async throws -> Data {
        var req = try request(method, path)
        if let body {
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            req.httpBody = try JSON.encoder.encode(body)
        }
        return try await perform(req)
    }

    private struct IDs: Encodable { var ids: [String] }

    private func perform(_ req: URLRequest) async throws -> Data {
        let (data, response) = try await session.data(for: req)
        guard let http = response as? HTTPURLResponse else { throw APIError.invalidResponse }
        guard (200..<300).contains(http.statusCode) else {
            struct ErrorBody: Decodable { var error: String }
            let message = (try? JSONDecoder().decode(ErrorBody.self, from: data))?.error
            // A 401 from claim means a wrong claim key, not an ended session.
            if http.statusCode == 401, req.value(forHTTPHeaderField: "Authorization") != nil,
               req.url?.path.hasSuffix("/api/frames/claim") == false {
                onUnauthorized()
            }
            throw APIError.status(http.statusCode, message)
        }
        return data
    }

    private func decode<Out: Decodable>(_ data: Data) throws -> Out {
        do {
            return try JSON.decoder.decode(Out.self, from: data)
        } catch {
            throw APIError.invalidResponse
        }
    }

    private func escaped(_ segment: String) -> String {
        segment.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed.subtracting(CharacterSet(charactersIn: "/"))) ?? segment
    }

    private struct Empty: Encodable {}
}

private extension String {
    func trimmingSuffix(_ suffix: String) -> String {
        hasSuffix(suffix) ? String(dropLast(suffix.count)) : self
    }
}

/// Plain words for an error, for alerts and inline messages.
func userMessage(for error: Error) -> String {
    if let url = error as? URLError {
        switch url.code {
        case .notConnectedToInternet, .networkConnectionLost: return "You're offline. Check your connection and try again."
        case .timedOut: return "The Frames server took too long to answer. Try again."
        case .cannotFindHost, .cannotConnectToHost: return "Couldn't reach the Frames server. Try again in a minute."
        default: return "Couldn't reach the Frames server. Try again."
        }
    }
    return (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
}
