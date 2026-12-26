#if DEBUG
import Foundation
import UIKit

/// `-SampleData`: the app runs against an in-memory server with a few frames and albums of
/// generated gradient photos, for screenshots and SwiftUI previews. Every request still goes
/// through the real `APIClient`; this answers it instead of the network.
enum SampleMode {
    static var isOn: Bool {
        ProcessInfo.processInfo.arguments.contains("-SampleData")
            || ProcessInfo.processInfo.environment["XCODE_RUNNING_FOR_PREVIEWS"] == "1"
    }

    static let baseURL = URL(string: "https://sample.frames.invalid")!
    static let setupCode = "frames://setup?id=SAMPLEFRAME7Q2CX&ssid=Frame-7Q2C&pass=sample-pass&key=SAMPLECLAIMKEYABCDEFGH2345"

    static func makeAPI() -> APIClient {
        APIClient(baseURL: baseURL, session: SampleServer.session(), token: { "sample-session" })
    }
}

final class SampleServer: URLProtocol {
    static func session() -> URLSession {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [SampleServer.self]
        return URLSession(configuration: config)
    }

    override class func canInit(with request: URLRequest) -> Bool { request.url?.host() == SampleMode.baseURL.host() }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func stopLoading() {}

    override func startLoading() {
        let body = request.httpBody ?? request.httpBodyStream.map(Self.read) ?? Data()
        let (status, data, type) = SampleState.shared.handle(request, body: body)
        // A short, honest delay so loading states and animations show.
        DispatchQueue.global().asyncAfter(deadline: .now() + (type == "image/jpeg" ? 0.15 : 0.25)) { [self] in
            let response = HTTPURLResponse(url: request.url!, statusCode: status, httpVersion: "HTTP/1.1",
                                           headerFields: ["Content-Type": type])!
            client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: data)
            client?.urlProtocolDidFinishLoading(self)
        }
    }

    private static func read(_ stream: InputStream) -> Data {
        stream.open()
        defer { stream.close() }
        var data = Data()
        var buffer = [UInt8](repeating: 0, count: 64 * 1024)
        while stream.hasBytesAvailable {
            let n = stream.read(&buffer, maxLength: buffer.count)
            if n <= 0 { break }
            data.append(buffer, count: n)
        }
        return data
    }
}

/// The sample household. Lock-protected; requests arrive on URLSession's threads.
final class SampleState: @unchecked Sendable {
    static let shared = SampleState()

    private let lock = NSLock()
    private var me: Me
    private var frames: [Frame] = []
    private var albums: [Album] = []
    private var photos: [String: [Photo]] = [:]
    private var events: [String: [FrameEvent]] = [:]
    private var uploads: [String: Data] = [:]
    private var rendered: [String: Data] = [:]

    private init() {
        me = Me(user: User(id: "u1", name: "Nathan", email: nil), household: Household(id: "h1", name: "Home"))
        let now = Date()
        func album(_ id: String, _ name: String, _ kind: AlbumKind, count: Int, portraitEvery: Int) {
            var list: [Photo] = []
            for i in 0..<count {
                let portrait = i % portraitEvery == portraitEvery - 1
                list.append(Photo(id: "\(id)-\(i)", albumId: id, width: portrait ? 1536 : 2048, height: portrait ? 2048 : 1536,
                                  takenAt: now.addingTimeInterval(-Double(i + 3) * 86_400 * 9),
                                  addedAt: now.addingTimeInterval(-Double(i) * 3_600),
                                  sourceId: kind == .shared ? "sample-asset-\(id)-\(i)" : nil))
            }
            photos[id] = list
            albums.append(Album(id: id, name: name, kind: kind, sourceId: kind == .shared ? "sample-shared-\(id)" : nil,
                                photoCount: count, coverPhotoId: list.first?.id, previewPhotoIds: list.prefix(4).map(\.id),
                                lastSyncedAt: kind == .shared ? now.addingTimeInterval(-7_200) : nil,
                                lastSyncedBy: kind == .shared ? "Nathan" : nil))
        }
        album("family", "Family 2026", .upload, count: 14, portraitEvery: 4)
        album("beach", "Beach week", .shared, count: 9, portraitEvery: 3)
        album("grandma", "For Grandma", .upload, count: 6, portraitEvery: 2)
        album("garden", "Garden", .upload, count: 3, portraitEvery: 5)

        // Places on most photos, captions on a few.
        let places: [String: [String]] = [
            "family": ["Oakland, California", "Lake Tahoe, Nevada", "Golden Gate Park, California", "Sonoma, California"],
            "beach": ["Pismo Beach, California", "Avila Beach, California", "Morro Bay, California"],
            "grandma": ["Portland, Oregon", "Kyoto, Japan"],
            "garden": ["Oakland, California"],
        ]
        let captions: [String: String] = [
            "beach-1": "First swim of the summer",
            "beach-4": "Sandcastle engineering, day three. The moat held.",
            "family-0": "Grandpa's 80th",
            "family-3": "Hot chocolate after the snowball fight",
            "grandma-1": "Miss you, Grandma!",
            "garden-0": "The tomatoes finally came in",
        ]
        let positions: [String: CaptionPosition] = ["beach-4": .topRight, "grandma-1": .bottomCenter]
        for (albumId, list) in photos {
            let names = places[albumId] ?? []
            photos[albumId] = list.enumerated().map { i, photo in
                var photo = photo
                if !names.isEmpty, i % 5 != 4 { photo.location = names[i % names.count] }
                photo.caption = captions[photo.id]
                photo.captionPosition = positions[photo.id] ?? .default
                return photo
            }
        }

        frames = [
            Frame(id: "kitchen", name: "Kitchen", orientation: .landscape, intervalSeconds: 60, nightOff: .standard,
                  awake: true, online: true, lastSeenAt: now, albumIds: ["family", "beach"],
                  current: CurrentPhoto(photoId: "beach-1", albumId: "beach"), model: "FR-10",
                  screen: Screen(width: 1280, height: 800), hasMotionSensor: true),
            Frame(id: "hallway", name: "Hallway", orientation: .portrait, intervalSeconds: 300, nightOff: nil,
                  awake: true, online: true, lastSeenAt: now, albumIds: ["grandma"],
                  current: CurrentPhoto(photoId: "grandma-1", albumId: "grandma"), model: "FR-10",
                  screen: Screen(width: 1280, height: 800), hasMotionSensor: false),
            Frame(id: "den", name: "Den", orientation: .landscape, intervalSeconds: 3600, nightOff: .standard,
                  awake: false, online: true, lastSeenAt: now, albumIds: ["garden"],
                  current: CurrentPhoto(photoId: "garden-0", albumId: "garden"), model: "FR-10",
                  screen: Screen(width: 1024, height: 600), hasMotionSensor: false),
            Frame(id: "studio", name: "Studio", orientation: .landscape, intervalSeconds: 60, nightOff: nil,
                  awake: true, online: false, lastSeenAt: now.addingTimeInterval(-5_400), albumIds: ["family"],
                  current: CurrentPhoto(photoId: "family-2", albumId: "family"), model: "FR-10",
                  screen: Screen(width: 1280, height: 800), hasMotionSensor: false),
        ]
        events["kitchen"] = [
            FrameEvent(kind: "touched", at: now.addingTimeInterval(-600), detail: "next", photoId: "beach-1"),
            FrameEvent(kind: "moved", at: now.addingTimeInterval(-5_000), detail: nil),
            FrameEvent(kind: "touched", at: now.addingTimeInterval(-90_000), detail: "previous"),
            FrameEvent(kind: "slept", at: now.addingTimeInterval(-100_000), detail: nil),
            FrameEvent(kind: "woke", at: now.addingTimeInterval(-70_000), detail: nil),
        ]
        events["hallway"] = [FrameEvent(kind: "touched", at: now.addingTimeInterval(-86_400), detail: "tap")]
        events["studio"] = [FrameEvent(kind: "offline", at: now.addingTimeInterval(-5_100), detail: nil)]
    }

    // MARK: Routing

    func handle(_ request: URLRequest, body: Data) -> (Int, Data, String) {
        lock.lock()
        defer { lock.unlock() }
        let method = request.httpMethod ?? "GET"
        let parts = (request.url?.path ?? "").split(separator: "/").map(String.init)
        let query = URLComponents(url: request.url!, resolvingAgainstBaseURL: false)?.queryItems ?? []
        func json(_ value: some Encodable, _ status: Int = 200) -> (Int, Data, String) {
            (status, (try? JSON.encoder.encode(value)) ?? Data(), "application/json")
        }
        let empty: (Int, Data, String) = (204, Data(), "application/json")
        let notFound: (Int, Data, String) = (404, Data(#"{"error":"not found"}"#.utf8), "application/json")
        let obj = (try? JSONSerialization.jsonObject(with: body)) as? [String: Any] ?? [:]

        /// Matches "GET api/frames/*" style routes; returns the * segments.
        func route(_ m: String, _ pattern: String) -> [String]? {
            guard m == method else { return nil }
            let want = pattern.split(separator: "/").map(String.init)
            guard want.count == parts.count else { return nil }
            var captures: [String] = []
            for (w, p) in zip(want, parts) {
                if w == "*" { captures.append(p) } else if w != p { return nil }
            }
            return captures
        }

        if route("GET", "api/me") != nil {
            return json(me)
        } else if route("PATCH", "api/me") != nil {
            if let n = obj["notify"] as? [String: Bool] {
                me.notify = NotifySettings(touched: n["touched"] ?? true, moved: n["moved"] ?? true, offline: n["offline"] ?? true)
            }
            return json(me)
        } else if route("POST", "api/auth/signout") != nil || route("POST", "api/devices") != nil || route("DELETE", "api/devices/*") != nil {
            return empty
        } else if route("POST", "api/auth/apple") != nil {
            return json(AuthResponse(token: "sample-session", user: me.user, household: me.household))

        } else if route("PUT", "api/frames/order") != nil {
            let ids = obj["ids"] as? [String] ?? []
            guard Set(ids) == Set(frames.map(\.id)), ids.count == frames.count else { return (400, Data(#"{"error":"ids don't match"}"#.utf8), "application/json") }
            frames = Reorder.apply(ids, to: frames)
            return empty
        } else if route("PUT", "api/albums/order") != nil {
            let ids = obj["ids"] as? [String] ?? []
            guard Set(ids) == Set(albums.map(\.id)), ids.count == albums.count else { return (400, Data(#"{"error":"ids don't match"}"#.utf8), "application/json") }
            albums = Reorder.apply(ids, to: albums)
            return empty
        } else if let c = route("PUT", "api/albums/*/photos/order") { let id = c[0]
            let ids = obj["ids"] as? [String] ?? []
            let list = photos[id] ?? []
            guard Set(ids) == Set(list.map(\.id)), ids.count == list.count else { return (400, Data(#"{"error":"ids don't match"}"#.utf8), "application/json") }
            photos[id] = Reorder.apply(ids, to: list)
            refreshAlbum(id)
            return empty
        } else if route("GET", "api/frames") != nil {
            struct Out: Encodable { var frames: [Frame] }
            return json(Out(frames: frames))
        } else if route("POST", "api/frames/claim") != nil {
            let id = obj["frameId"] as? String ?? "frame-new"
            if let existing = frames.first(where: { $0.id == id }) { return json(existing, 201) }
            let frame = Frame(id: id, name: obj["name"] as? String ?? "Living room",
                              orientation: Orientation(rawValue: obj["orientation"] as? String ?? "") ?? .landscape,
                              intervalSeconds: 60, nightOff: .standard, awake: true, online: true, lastSeenAt: Date(),
                              albumIds: ["family"], current: CurrentPhoto(photoId: "family-5", albumId: "family"),
                              model: "FR-10", screen: Screen(width: 1280, height: 800), hasMotionSensor: true)
            frames.append(frame)
            events[id] = [FrameEvent(kind: "added", at: Date(), detail: nil)]
            return json(frame, 201)
        } else if let c = route("GET", "api/frames/*") { let id = c[0]
            return frames.first { $0.id == id }.map { json($0) } ?? notFound
        } else if let c = route("PATCH", "api/frames/*") { let id = c[0]
            guard let i = frames.firstIndex(where: { $0.id == id }) else { return notFound }
            if let name = obj["name"] as? String { frames[i].name = name }
            if let o = obj["orientation"] as? String, let value = Orientation(rawValue: o) { frames[i].orientation = value }
            if let interval = obj["intervalSeconds"] as? Int { frames[i].intervalSeconds = interval }
            if obj.keys.contains("nightOff") {
                let n = obj["nightOff"] as? [String: String]
                frames[i].nightOff = n.map { NightOff(start: $0["start"] ?? "22:00", end: $0["end"] ?? "07:00") }
            }
            if let on = obj["showCaptions"] as? Bool { frames[i].showCaptions = on }
            if let on = obj["showLocation"] as? Bool { frames[i].showLocation = on }
            if let ids = obj["albumIds"] as? [String] {
                frames[i].albumIds = ids
                if let current = frames[i].current?.albumId, !ids.contains(current) { frames[i].current = playlist(frames[i]).first }
                if frames[i].current == nil { frames[i].current = playlist(frames[i]).first }
            }
            return json(frames[i])
        } else if let c = route("DELETE", "api/frames/*") { let id = c[0]
            frames.removeAll { $0.id == id }
            return empty
        } else if let c = route("POST", "api/frames/*/commands") { let id = c[0]
            guard let i = frames.firstIndex(where: { $0.id == id }) else { return notFound }
            let list = playlist(frames[i])
            let index = list.firstIndex { $0.photoId == frames[i].current?.photoId } ?? 0
            switch obj["action"] as? String {
            case "next" where !list.isEmpty: frames[i].current = list[(index + 1) % list.count]; frames[i].awake = true
            case "previous" where !list.isEmpty: frames[i].current = list[(index - 1 + list.count) % list.count]; frames[i].awake = true
            case "show":
                if let pid = obj["photoId"] as? String, let photo = allPhotos.first(where: { $0.id == pid }) {
                    frames[i].current = CurrentPhoto(photoId: pid, albumId: photo.albumId)
                    frames[i].awake = true
                }
            case "sleep": frames[i].awake = false; events[id, default: []].insert(FrameEvent(kind: "slept", at: Date()), at: 0)
            case "wake": frames[i].awake = true; events[id, default: []].insert(FrameEvent(kind: "woke", at: Date()), at: 0)
            default: break
            }
            return (202, Data(), "application/json")
        } else if let c = route("GET", "api/frames/*/events") { let id = c[0]
            struct Out: Encodable { var events: [FrameEvent] }
            let limit = Int(query.first { $0.name == "limit" }?.value ?? "") ?? 20
            return json(Out(events: Array((events[id] ?? []).prefix(limit))))

        } else if route("GET", "api/albums") != nil {
            struct Out: Encodable { var albums: [Album] }
            return json(Out(albums: albums))
        } else if route("POST", "api/albums") != nil {
            let album = Album(id: "album-\(UUID().uuidString.prefix(6))", name: obj["name"] as? String ?? "New album",
                              kind: AlbumKind(rawValue: obj["kind"] as? String ?? "") ?? .upload,
                              sourceId: obj["sourceId"] as? String)
            albums.insert(album, at: 0)
            photos[album.id] = []
            return json(album, 201)
        } else if let c = route("PATCH", "api/albums/*") { let id = c[0]
            guard let i = albums.firstIndex(where: { $0.id == id }) else { return notFound }
            if let name = obj["name"] as? String { albums[i].name = name }
            if obj.keys.contains("coverPhotoId") {
                albums[i].coverPhotoId = obj["coverPhotoId"] as? String
                refreshAlbum(id)
            }
            return json(albums[i])
        } else if let c = route("DELETE", "api/albums/*") { let id = c[0]
            albums.removeAll { $0.id == id }
            photos[id] = nil
            for i in frames.indices { frames[i].albumIds.removeAll { $0 == id } }
            return empty
        } else if let c = route("GET", "api/albums/*/photos") { let id = c[0]
            struct Out: Encodable { var photos: [Photo] }
            return json(Out(photos: photos[id] ?? []))
        } else if let c = route("POST", "api/albums/*/photos") { let id = c[0]
            guard albums.contains(where: { $0.id == id }) else { return notFound }
            let pid = request.value(forHTTPHeaderField: "X-Photo-Id") ?? UUID().uuidString
            if let existing = photos[id]?.first(where: { $0.id == pid }) { return json(existing) }
            let size = UIImage(data: body)?.size ?? CGSize(width: 2048, height: 1536)
            func header(_ name: String) -> String? {
                request.value(forHTTPHeaderField: name)?.removingPercentEncoding.flatMap { $0.isEmpty ? nil : $0 }
            }
            let photo = Photo(id: pid, albumId: id, width: Int(size.width), height: Int(size.height),
                              takenAt: request.value(forHTTPHeaderField: "X-Taken-At").flatMap(RFC3339.date(from:)),
                              addedAt: Date(), sourceId: request.value(forHTTPHeaderField: "X-Source-Id"),
                              caption: header("X-Caption"), location: header("X-Location"),
                              captionPosition: CaptionPosition(rawValue: request.value(forHTTPHeaderField: "X-Caption-Position") ?? "") ?? .default)
            uploads[pid] = body
            photos[id, default: []].insert(photo, at: 0)
            refreshAlbum(id)
            if let frameId = query.first(where: { $0.name == "showOn" })?.value, let i = frames.firstIndex(where: { $0.id == frameId }) {
                frames[i].current = CurrentPhoto(photoId: pid, albumId: id)
            }
            return json(photo, 201)
        } else if let c = route("POST", "api/albums/*/sync") { let id = c[0]
            let keep = Set(obj["sourceIds"] as? [String] ?? [])
            let before = photos[id]?.count ?? 0
            photos[id]?.removeAll { !keep.contains($0.sourceId ?? "") }
            refreshAlbum(id)
            struct Out: Encodable { var removed: Int }
            return json(Out(removed: before - (photos[id]?.count ?? 0)))
        } else if let c = route("PATCH", "api/photos/*") { let id = c[0]
            guard let albumId = photos.first(where: { $0.value.contains { $0.id == id } })?.key,
                  let i = photos[albumId]?.firstIndex(where: { $0.id == id }) else { return notFound }
            if obj.keys.contains("captionPosition") {
                guard let p = (obj["captionPosition"] as? String).flatMap(CaptionPosition.init(rawValue:)) else {
                    return (400, Data(#"{"error":"captionPosition must be one of the six positions"}"#.utf8), "application/json")
                }
                photos[albumId]?[i].captionPosition = p
            }
            if obj.keys.contains("caption") {
                let text = obj["caption"] as? String ?? ""
                guard text.count <= Caption.maxLength else { return (400, Data(#"{"error":"caption is too long"}"#.utf8), "application/json") }
                photos[albumId]?[i].caption = text.isEmpty ? nil : text
            }
            if obj.keys.contains("location") {
                let text = obj["location"] as? String ?? ""
                photos[albumId]?[i].location = text.isEmpty ? nil : text
            }
            return json(photos[albumId]![i])
        } else if let c = route("DELETE", "api/photos/*") { let id = c[0]
            for key in photos.keys { photos[key]?.removeAll { $0.id == id } }
            albums.map(\.id).forEach(refreshAlbum)
            return empty
        } else if let c = route("GET", "api/photos/*") { let id = c[0]
            let size = PhotoSize(rawValue: query.first { $0.name == "size" }?.value ?? "") ?? .thumb
            return (200, image(id, size: size), "image/jpeg")
        } else {
            return notFound
        }
    }

    private var allPhotos: [Photo] { photos.values.flatMap { $0 } }

    private func playlist(_ frame: Frame) -> [CurrentPhoto] {
        albums.filter { frame.albumIds.contains($0.id) }.flatMap { album in
            (photos[album.id] ?? []).map { CurrentPhoto(photoId: $0.id, albumId: album.id) }
        }
    }

    private func refreshAlbum(_ id: String) {
        guard let i = albums.firstIndex(where: { $0.id == id }) else { return }
        let list = photos[id] ?? []
        albums[i].photoCount = list.count
        if let cover = albums[i].coverPhotoId, !list.contains(where: { $0.id == cover }) { albums[i].coverPhotoId = nil }
        let cover = albums[i].coverPhotoId ?? list.first?.id
        albums[i].previewPhotoIds = Array(([cover].compactMap { $0 } + list.map(\.id).filter { $0 != cover }).prefix(4))
    }

    // MARK: Generated photos

    private func image(_ id: String, size: PhotoSize) -> Data {
        let key = "\(id)/\(size.rawValue)"
        if let hit = rendered[key] { return hit }
        let data: Data
        if let upload = uploads[id] {
            data = ImagePrep.jpeg(from: upload, maxEdge: size == .thumb ? 400 : 2048) ?? upload
        } else {
            let photo = allPhotos.first { $0.id == id }
            let portrait = (photo?.height ?? 0) > (photo?.width ?? 1)
            let long: CGFloat = size == .thumb ? 400 : 1600
            let canvas = portrait ? CGSize(width: long * 0.75, height: long) : CGSize(width: long, height: long * 0.75)
            data = SamplePhotoArt.jpeg(seed: id, size: canvas)
        }
        rendered[key] = data
        return data
    }
}

/// Soft landscape-like gradients: a sky, a glow and two hills, in a palette picked from the id.
enum SamplePhotoArt {
    static let palettes: [(UInt32, UInt32, UInt32)] = [
        (0xF4C9A0, 0xC9895F, 0x6E4A36), (0x9CC3C9, 0x4F9BB8, 0x234B5E), (0xE9D59A, 0xD0B16A, 0x6B6A3A),
        (0xD8B4C8, 0xB56F84, 0x5C3343), (0xB9CDA4, 0x8FA86B, 0x3F5530), (0xF1B58F, 0xD98E6B, 0x7A3B2B),
        (0xC4C0E6, 0x7A6FB0, 0x352F57), (0xE7C6A5, 0xA57A5A, 0x4B3527), (0xA9C7DE, 0x6F8FB5, 0x2E3F5A),
        (0xF3D7B6, 0xE0B97A, 0x8A5B33),
    ]

    static func jpeg(seed: String, size: CGSize) -> Data {
        var hash: UInt64 = 1469598103934665603
        for byte in seed.utf8 { hash = (hash ^ UInt64(byte)) &* 1099511628211 }
        let palette = palettes[Int(hash % UInt64(palettes.count))]
        let sky = Theme.uiColor(palette.0), mid = Theme.uiColor(palette.1), deep = Theme.uiColor(palette.2)
        let r1 = CGFloat((hash >> 8) % 100) / 100, r2 = CGFloat((hash >> 16) % 100) / 100, r3 = CGFloat((hash >> 24) % 100) / 100

        let format = UIGraphicsImageRendererFormat()
        format.scale = 1
        let image = UIGraphicsImageRenderer(size: size, format: format).image { ctx in
            let cg = ctx.cgContext
            let w = size.width, h = size.height
            let colors = [sky.cgColor, mid.cgColor] as CFArray
            let gradient = CGGradient(colorsSpace: CGColorSpaceCreateDeviceRGB(), colors: colors, locations: [0, 1])!
            cg.drawLinearGradient(gradient, start: .zero, end: CGPoint(x: w * 0.3, y: h), options: [])

            let sun = CGPoint(x: w * (0.2 + r1 * 0.6), y: h * (0.2 + r2 * 0.2))
            let glow = CGGradient(colorsSpace: CGColorSpaceCreateDeviceRGB(),
                                  colors: [UIColor.white.withAlphaComponent(0.75).cgColor, UIColor.white.withAlphaComponent(0).cgColor] as CFArray,
                                  locations: [0, 1])!
            cg.drawRadialGradient(glow, startCenter: sun, startRadius: 0, endCenter: sun, endRadius: min(w, h) * 0.35, options: [])

            func hill(base: CGFloat, peak: CGFloat, shift: CGFloat, color: UIColor) {
                let path = UIBezierPath()
                path.move(to: CGPoint(x: 0, y: h * base))
                path.addCurve(to: CGPoint(x: w, y: h * (base - 0.05)),
                              controlPoint1: CGPoint(x: w * shift, y: h * peak),
                              controlPoint2: CGPoint(x: w * (1 - shift), y: h * (base + 0.1)))
                path.addLine(to: CGPoint(x: w, y: h))
                path.addLine(to: CGPoint(x: 0, y: h))
                path.close()
                color.setFill()
                path.fill()
            }
            hill(base: 0.72, peak: 0.45 + r3 * 0.15, shift: 0.25 + r1 * 0.3, color: mid.withAlphaComponent(0.85))
            hill(base: 0.86, peak: 0.65, shift: 0.55 - r2 * 0.3, color: deep.withAlphaComponent(0.9))
        }
        return image.jpegData(compressionQuality: 0.8) ?? Data()
    }
}

/// Setup over a pretend hotspot, so the add-frame flow can be walked through in sample mode.
struct SampleSetupClient: FrameSetupClienting {
    func frameKeys() async throws -> FrameKeys { FrameKeys(frameId: "SAMPLEFRAME7Q2CX", claimKey: "SAMPLEKEYAAAABBBBCCCCDDDD2") }
    func info() async throws -> SetupInfo { SetupInfo(frameId: "SAMPLEFRAME7Q2CX", model: "FR-10", screen: Screen(width: 1280, height: 800), mode: "setup") }
    func networks() async throws -> [SetupNetwork] {
        try await Task.sleep(for: .seconds(1))
        return [SetupNetwork(ssid: "Coleman IoT", signal: 4, secure: true),
                SetupNetwork(ssid: "Coleman Home", signal: 3, secure: true),
                SetupNetwork(ssid: "Neighbors", signal: 1, secure: true)]
    }
    func sendWifi(ssid: String, password: String) async throws {}
    func status() async throws -> SetupStatus { SetupStatus(mode: "online", lastError: nil) }
}

struct SampleHotspot: HotspotJoining {
    func join(ssid: String, passphrase: String) async throws { try await Task.sleep(for: .seconds(1.2)) }
    func leave(ssid: String) async {}
}

extension AppModel {
    /// A signed-in model on the sample server, for previews.
    static func sample() -> AppModel {
        let model = AppModel(api: SampleMode.makeAPI())
        Task { await model.didSignIn() }
        return model
    }
}
#endif
