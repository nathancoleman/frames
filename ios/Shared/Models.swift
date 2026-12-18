import Foundation

// Types for the app ⇄ server API (docs/api.md, section 1). Decoding is lenient: a field the server
// leaves out falls back to a sensible default, so a newer or older server never breaks the app.

struct User: Codable, Hashable, Sendable {
    var id: String
    var name: String
    var email: String?
}

struct Household: Codable, Hashable, Sendable {
    var id: String
    var name: String
}

struct NotifySettings: Codable, Hashable, Sendable {
    var touched: Bool
    var moved: Bool
    var offline: Bool

    static let allOn = NotifySettings(touched: true, moved: true, offline: true)
}

struct Me: Codable, Hashable, Sendable {
    var user: User
    var household: Household
    var notify: NotifySettings

    init(user: User, household: Household, notify: NotifySettings = .allOn) {
        self.user = user
        self.household = household
        self.notify = notify
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        user = try c.decode(User.self, forKey: .user)
        household = try c.decode(Household.self, forKey: .household)
        notify = try c.decodeIfPresent(NotifySettings.self, forKey: .notify) ?? .allOn
    }
}

struct AuthResponse: Codable, Sendable {
    var token: String
    var user: User
    var household: Household
}

// MARK: - Frames

enum Orientation: String, Codable, CaseIterable, Hashable, Sendable {
    case auto, landscape, portrait // pickers list them in this order

    init(from decoder: Decoder) throws {
        self = Orientation(rawValue: try decoder.singleValueContainer().decode(String.self)) ?? .landscape
    }

    var label: String {
        switch self {
        case .landscape: "Landscape"
        case .portrait: "Portrait"
        case .auto: "Auto"
        }
    }
}

struct NightOff: Codable, Hashable, Sendable {
    var start: String
    var end: String

    static let standard = NightOff(start: "22:00", end: "07:00")

    /// "HH:mm" as today's date at that time, for a time picker.
    static func date(_ hhmm: String) -> Date {
        let parts = hhmm.split(separator: ":").compactMap { Int($0) }
        let h = parts.first ?? 0, m = parts.count > 1 ? parts[1] : 0
        return Calendar.current.date(bySettingHour: h, minute: m, second: 0, of: Date()) ?? Date()
    }

    /// A picked time as "HH:mm".
    static func hhmm(_ date: Date) -> String {
        let c = Calendar.current.dateComponents([.hour, .minute], from: date)
        return String(format: "%02d:%02d", c.hour ?? 0, c.minute ?? 0)
    }
}

struct Screen: Codable, Hashable, Sendable {
    var width: Int
    var height: Int
}

struct CurrentPhoto: Codable, Hashable, Sendable {
    var photoId: String
    var albumId: String?
}

struct Frame: Codable, Identifiable, Hashable, Sendable {
    var id: String
    var name: String
    var orientation: Orientation
    var intervalSeconds: Int
    var nightOff: NightOff?
    var awake: Bool
    var online: Bool
    var lastSeenAt: Date?
    var albumIds: [String]
    var current: CurrentPhoto?
    var model: String?
    var screen: Screen?
    var hasMotionSensor: Bool
    var showCaptions: Bool
    var showLocation: Bool
    /// The way the frame last said it's standing (landscape or portrait); nil until it says.
    var standing: Orientation?
    /// Anyone at the frame can add a photo through the QR code on its touch controls.
    var guestUploads: Bool
    /// Photos someone hid from this frame's screen.
    var hiddenCount: Int
    /// Holding on the current photo, from its touch controls or the app.
    var paused: Bool = false
    /// Easy to see: bigger captions on a solid band, fewer and bigger controls on the frame.
    var easyToSee: Bool = false
    /// Screen brightness, 10 to 100 percent.
    var brightness: Int = 100

    init(id: String, name: String, orientation: Orientation = .landscape, intervalSeconds: Int = 60,
         nightOff: NightOff? = nil, awake: Bool = true, online: Bool = true, lastSeenAt: Date? = nil,
         albumIds: [String] = [], current: CurrentPhoto? = nil, model: String? = nil, screen: Screen? = nil,
         hasMotionSensor: Bool = false, showCaptions: Bool = true, showLocation: Bool = true,
         guestUploads: Bool = true, hiddenCount: Int = 0) {
        self.id = id
        self.name = name
        self.orientation = orientation
        self.intervalSeconds = intervalSeconds
        self.nightOff = nightOff
        self.awake = awake
        self.online = online
        self.lastSeenAt = lastSeenAt
        self.albumIds = albumIds
        self.current = current
        self.model = model
        self.screen = screen
        self.hasMotionSensor = hasMotionSensor
        self.showCaptions = showCaptions
        self.showLocation = showLocation
        self.guestUploads = guestUploads
        self.hiddenCount = hiddenCount
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        orientation = try c.decodeIfPresent(Orientation.self, forKey: .orientation) ?? .landscape
        intervalSeconds = try c.decodeIfPresent(Int.self, forKey: .intervalSeconds) ?? 60
        nightOff = try c.decodeIfPresent(NightOff.self, forKey: .nightOff)
        awake = try c.decodeIfPresent(Bool.self, forKey: .awake) ?? true
        online = try c.decodeIfPresent(Bool.self, forKey: .online) ?? false
        lastSeenAt = try c.decodeIfPresent(Date.self, forKey: .lastSeenAt)
        albumIds = try c.decodeIfPresent([String].self, forKey: .albumIds) ?? []
        standing = try c.decodeIfPresent(Orientation.self, forKey: .standing)
        current = try c.decodeIfPresent(CurrentPhoto.self, forKey: .current)
        model = try c.decodeIfPresent(String.self, forKey: .model)
        screen = try c.decodeIfPresent(Screen.self, forKey: .screen)
        hasMotionSensor = try c.decodeIfPresent(Bool.self, forKey: .hasMotionSensor) ?? false
        showCaptions = try c.decodeIfPresent(Bool.self, forKey: .showCaptions) ?? true
        showLocation = try c.decodeIfPresent(Bool.self, forKey: .showLocation) ?? true
        guestUploads = try c.decodeIfPresent(Bool.self, forKey: .guestUploads) ?? true
        hiddenCount = try c.decodeIfPresent(Int.self, forKey: .hiddenCount) ?? 0
        paused = try c.decodeIfPresent(Bool.self, forKey: .paused) ?? false
        easyToSee = try c.decodeIfPresent(Bool.self, forKey: .easyToSee) ?? false
        brightness = try c.decodeIfPresent(Int.self, forKey: .brightness).map { max(10, $0) } ?? 100
    }

    enum Status: Hashable, Sendable {
        case showing, asleep, offline(since: Date?)
    }

    var status: Status {
        if !online { return .offline(since: lastSeenAt) }
        return awake ? .showing : .asleep
    }

    /// The orientation the frame has right now, for drawing its thumbnail.
    var isPortrait: Bool {
        if orientation == .portrait { return true }
        if orientation == .auto {
            if let standing { return standing == .portrait }
            if let screen { return screen.height > screen.width }
        }
        return false
    }
}

/// A partial update for `PATCH /api/frames/{id}`. Only set fields are sent; `nightOff: .some(nil)`
/// sends JSON null, which turns night-off mode off.
struct FramePatch: Encodable, Equatable, Sendable {
    var name: String?
    var orientation: Orientation?
    var intervalSeconds: Int?
    var nightOff: NightOff??
    var albumIds: [String]?
    var showCaptions: Bool?
    var showLocation: Bool?
    var guestUploads: Bool?
    var easyToSee: Bool?
    var brightness: Int?

    init(name: String? = nil, orientation: Orientation? = nil, intervalSeconds: Int? = nil,
         nightOff: NightOff?? = nil, albumIds: [String]? = nil, showCaptions: Bool? = nil, showLocation: Bool? = nil,
         guestUploads: Bool? = nil, easyToSee: Bool? = nil, brightness: Int? = nil) {
        self.name = name
        self.orientation = orientation
        self.intervalSeconds = intervalSeconds
        self.nightOff = nightOff
        self.albumIds = albumIds
        self.showCaptions = showCaptions
        self.showLocation = showLocation
        self.guestUploads = guestUploads
        self.easyToSee = easyToSee
        self.brightness = brightness
    }

    enum CodingKeys: String, CodingKey { case name, orientation, intervalSeconds, nightOff, albumIds, showCaptions, showLocation, guestUploads, easyToSee, brightness }

    func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encodeIfPresent(name, forKey: .name)
        try c.encodeIfPresent(orientation, forKey: .orientation)
        try c.encodeIfPresent(intervalSeconds, forKey: .intervalSeconds)
        if let nightOff {
            if let value = nightOff { try c.encode(value, forKey: .nightOff) } else { try c.encodeNil(forKey: .nightOff) }
        }
        try c.encodeIfPresent(albumIds, forKey: .albumIds)
        try c.encodeIfPresent(showCaptions, forKey: .showCaptions)
        try c.encodeIfPresent(showLocation, forKey: .showLocation)
        try c.encodeIfPresent(guestUploads, forKey: .guestUploads)
        try c.encodeIfPresent(easyToSee, forKey: .easyToSee)
        try c.encodeIfPresent(brightness, forKey: .brightness)
    }
}

struct ClaimRequest: Codable, Hashable, Sendable {
    var frameId: String
    var claimKey: String
    var name: String
    /// nil lets the server choose: auto for a frame with a motion sensor, else landscape.
    var orientation: Orientation?
}

enum FrameAction: String, Codable, Sendable {
    case next, previous, show, sleep, wake, pause, play
}

struct FrameEvent: Codable, Hashable, Sendable {
    var kind: String
    var at: Date
    var detail: String?
    var photoId: String?

    init(kind: String, at: Date, detail: String? = nil, photoId: String? = nil) {
        self.kind = kind
        self.at = at
        self.detail = detail
        self.photoId = photoId
    }
}

// MARK: - Albums and photos

enum AlbumKind: String, Codable, Hashable, Sendable {
    case upload, shared

    init(from decoder: Decoder) throws {
        self = AlbumKind(rawValue: try decoder.singleValueContainer().decode(String.self)) ?? .upload
    }
}

struct Album: Codable, Identifiable, Hashable, Sendable {
    var id: String
    var name: String
    var kind: AlbumKind
    var sourceId: String?
    var photoCount: Int
    var coverPhotoId: String?
    /// The first four photos, cover first, for collage covers.
    var previewPhotoIds: [String]
    var lastSyncedAt: Date?
    var lastSyncedBy: String?

    init(id: String, name: String, kind: AlbumKind = .upload, sourceId: String? = nil, photoCount: Int = 0,
         coverPhotoId: String? = nil, previewPhotoIds: [String] = [], lastSyncedAt: Date? = nil, lastSyncedBy: String? = nil) {
        self.id = id
        self.name = name
        self.kind = kind
        self.sourceId = sourceId
        self.photoCount = photoCount
        self.coverPhotoId = coverPhotoId
        self.previewPhotoIds = previewPhotoIds
        self.lastSyncedAt = lastSyncedAt
        self.lastSyncedBy = lastSyncedBy
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        kind = try c.decodeIfPresent(AlbumKind.self, forKey: .kind) ?? .upload
        sourceId = try c.decodeIfPresent(String.self, forKey: .sourceId).flatMap { $0.isEmpty ? nil : $0 }
        photoCount = try c.decodeIfPresent(Int.self, forKey: .photoCount) ?? 0
        coverPhotoId = try c.decodeIfPresent(String.self, forKey: .coverPhotoId).flatMap { $0.isEmpty ? nil : $0 }
        previewPhotoIds = try c.decodeIfPresent([String].self, forKey: .previewPhotoIds) ?? coverPhotoId.map { [$0] } ?? []
        lastSyncedAt = try c.decodeIfPresent(Date.self, forKey: .lastSyncedAt)
        lastSyncedBy = try c.decodeIfPresent(String.self, forKey: .lastSyncedBy).flatMap { $0.isEmpty ? nil : $0 }
    }
}

struct NewAlbum: Codable, Hashable, Sendable {
    var name: String
    var kind: AlbumKind
    var sourceId: String?
}

/// Where a caption sits on the frame, relative to the screen as it stands.
/// How a frame shows a photo: covering the screen, the whole photo, or chosen by its shape.
enum PhotoFit: String, Codable, CaseIterable, Hashable, Sendable {
    case auto, cover, whole

    init(from decoder: Decoder) throws {
        self = PhotoFit(rawValue: try decoder.singleValueContainer().decode(String.self)) ?? .auto
    }

    var label: String {
        switch self {
        case .auto: "Auto"
        case .cover: "Cover the screen"
        case .whole: "Whole photo"
        }
    }

    /// What auto means for a photo of this shape on a screen of this aspect ratio: cover when the
    /// shapes are within 1.34× of each other, as the frame decides.
    func resolved(photoAspect: CGFloat, screenAspect: CGFloat) -> PhotoFit {
        guard self == .auto, photoAspect > 0, screenAspect > 0 else { return self == .auto ? .cover : self }
        let r = photoAspect / screenAspect
        return max(r, 1 / r) <= 1.34 ? .cover : .whole
    }
}

enum CaptionPosition: String, Codable, CaseIterable, Hashable, Sendable {
    case topLeft, topCenter, topRight, bottomLeft, bottomCenter, bottomRight

    static let `default` = CaptionPosition.bottomLeft

    init(from decoder: Decoder) throws {
        self = CaptionPosition(rawValue: (try? decoder.singleValueContainer().decode(String.self)) ?? "") ?? .default
    }

    var isTop: Bool { self == .topLeft || self == .topCenter || self == .topRight }

    /// 0 left, 1 center, 2 right.
    var column: Int {
        switch self {
        case .topLeft, .bottomLeft: 0
        case .topCenter, .bottomCenter: 1
        case .topRight, .bottomRight: 2
        }
    }

    init(top: Bool, column: Int) {
        switch (top, column) {
        case (true, 0): self = .topLeft
        case (true, 1): self = .topCenter
        case (true, _): self = .topRight
        case (false, 0): self = .bottomLeft
        case (false, 1): self = .bottomCenter
        default: self = .bottomRight
        }
    }

    var label: String {
        switch self {
        case .topLeft: "Top left"
        case .topCenter: "Top center"
        case .topRight: "Top right"
        case .bottomLeft: "Bottom left"
        case .bottomCenter: "Bottom center"
        case .bottomRight: "Bottom right"
        }
    }
}

/// Caption limits shared by the editor and the share extension.
enum Caption {
    static let maxLength = 200

    /// Collapses runs of whitespace and line breaks to single spaces (the frame draws it that
    /// way anyway) and caps the length; nil when nothing is left.
    static func clean(_ text: String?) -> String? {
        guard let text else { return nil }
        let collapsed = text.split(whereSeparator: { $0.isWhitespace || $0.isNewline }).joined(separator: " ")
        return collapsed.isEmpty ? nil : String(collapsed.prefix(maxLength))
    }
}

struct Photo: Codable, Identifiable, Hashable, Sendable {
    var id: String
    var albumId: String
    var width: Int
    var height: Int
    var takenAt: Date?
    var addedAt: Date?
    var sourceId: String?
    /// Text the frame shows over the photo, up to 200 characters.
    var caption: String?
    /// A place name worked out on the phone, such as "Pismo Beach, California".
    var location: String?
    var captionPosition: CaptionPosition
    var fit: PhotoFit

    init(id: String, albumId: String, width: Int = 0, height: Int = 0, takenAt: Date? = nil,
         addedAt: Date? = nil, sourceId: String? = nil, caption: String? = nil, location: String? = nil,
         captionPosition: CaptionPosition = .default, fit: PhotoFit = .auto) {
        self.id = id
        self.albumId = albumId
        self.width = width
        self.height = height
        self.takenAt = takenAt
        self.addedAt = addedAt
        self.sourceId = sourceId
        self.caption = caption
        self.location = location
        self.captionPosition = captionPosition
        self.fit = fit
    }

    var hasCaption: Bool { caption?.isEmpty == false }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        albumId = try c.decodeIfPresent(String.self, forKey: .albumId) ?? ""
        width = try c.decodeIfPresent(Int.self, forKey: .width) ?? 0
        height = try c.decodeIfPresent(Int.self, forKey: .height) ?? 0
        takenAt = try c.decodeIfPresent(Date.self, forKey: .takenAt)
        addedAt = try c.decodeIfPresent(Date.self, forKey: .addedAt)
        sourceId = try c.decodeIfPresent(String.self, forKey: .sourceId).flatMap { $0.isEmpty ? nil : $0 }
        caption = try c.decodeIfPresent(String.self, forKey: .caption).flatMap { $0.isEmpty ? nil : $0 }
        location = try c.decodeIfPresent(String.self, forKey: .location).flatMap { $0.isEmpty ? nil : $0 }
        captionPosition = try c.decodeIfPresent(CaptionPosition.self, forKey: .captionPosition) ?? .default
        fit = try c.decodeIfPresent(PhotoFit.self, forKey: .fit) ?? .auto
    }
}

/// A partial update for `PATCH /api/photos/{id}`. `caption` and `location` are sent as given:
/// `.some(nil)` sends null, which clears them. `captionPosition` is never null (the server
/// answers 400), so it's sent only when set.
struct PhotoPatch: Encodable, Equatable, Sendable {
    var caption: String??
    var location: String??
    var captionPosition: CaptionPosition?
    var fit: PhotoFit?

    init(caption: String?? = nil, location: String?? = nil, captionPosition: CaptionPosition? = nil,
         fit: PhotoFit? = nil) {
        self.caption = caption
        self.location = location
        self.captionPosition = captionPosition
        self.fit = fit
    }

    /// The patch that turns `old` into the given values, with blank text sent as null.
    init(from old: Photo, caption: String?, location: String?, position: CaptionPosition, fit: PhotoFit? = nil) {
        let caption = Caption.clean(caption)
        let location = Caption.clean(location)
        self.init(caption: caption != old.caption ? .some(caption) : nil,
                  location: location != old.location ? .some(location) : nil,
                  captionPosition: position != old.captionPosition ? position : nil,
                  fit: fit.flatMap { $0 != old.fit ? $0 : nil })
    }

    var isEmpty: Bool { caption == nil && location == nil && captionPosition == nil && fit == nil }

    /// The photo after this patch, for showing the change before the server answers.
    func applied(to photo: Photo) -> Photo {
        var out = photo
        if let caption { out.caption = caption }
        if let location { out.location = location }
        if let captionPosition { out.captionPosition = captionPosition }
        if let fit { out.fit = fit }
        return out
    }

    enum CodingKeys: String, CodingKey { case caption, location, captionPosition, fit }

    func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        if let caption {
            if let value = caption { try c.encode(value, forKey: .caption) } else { try c.encodeNil(forKey: .caption) }
        }
        if let location {
            if let value = location { try c.encode(value, forKey: .location) } else { try c.encodeNil(forKey: .location) }
        }
        try c.encodeIfPresent(captionPosition, forKey: .captionPosition)
        try c.encodeIfPresent(fit, forKey: .fit)
    }
}

enum PhotoSize: String, Sendable {
    case thumb, large
}

/// What to send with one photo upload.
struct PhotoUpload: Sendable {
    var jpeg: Data
    var photoId: String = UUID().uuidString
    var sourceId: String?
    var takenAt: Date?
    var showOn: String?
    var caption: String?
    /// A place name; never coordinates.
    var location: String?
    var captionPosition: CaptionPosition?
}

// MARK: - JSON

enum JSON {
    static let encoder: JSONEncoder = {
        let e = JSONEncoder()
        e.dateEncodingStrategy = .custom { date, encoder in
            var c = encoder.singleValueContainer()
            try c.encode(RFC3339.string(from: date))
        }
        return e
    }()

    static let decoder: JSONDecoder = {
        let d = JSONDecoder()
        d.dateDecodingStrategy = .custom { decoder in
            let c = try decoder.singleValueContainer()
            let s = try c.decode(String.self)
            guard let date = RFC3339.date(from: s) else {
                throw DecodingError.dataCorruptedError(in: c, debugDescription: "Not an RFC 3339 time: \(s)")
            }
            return date
        }
        return d
    }()
}

/// RFC 3339 with or without fractional seconds (Go writes fractions only when they're non-zero).
enum RFC3339 {
    // ISO8601DateFormatter is thread-safe.
    nonisolated(unsafe) private static let plain: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime]
        return f
    }()

    nonisolated(unsafe) private static let fractional: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f
    }()

    static func date(from string: String) -> Date? {
        plain.date(from: string) ?? fractional.date(from: string)
    }

    static func string(from date: Date) -> String {
        plain.string(from: date)
    }
}
