import CoreLocation
import Foundation
import ImageIO

/// A photo's GPS position. It stays on the phone: only the place name it turns into is uploaded.
struct Coordinate: Hashable, Sendable {
    var latitude: Double
    var longitude: Double

    var isValid: Bool {
        CLLocationCoordinate2DIsValid(CLLocationCoordinate2D(latitude: latitude, longitude: longitude))
            && !(latitude == 0 && longitude == 0)
    }

    /// Nearby photos (within about 100 m) share one geocode.
    var cacheKey: String {
        String(format: "%.3f,%.3f", latitude, longitude)
    }

    init(latitude: Double, longitude: Double) {
        self.latitude = latitude
        self.longitude = longitude
    }

    init?(_ location: CLLocation?) {
        guard let location else { return nil }
        self.init(latitude: location.coordinate.latitude, longitude: location.coordinate.longitude)
        guard isValid else { return nil }
    }

    /// The GPS position in a photo file's metadata (EXIF/TIFF GPS dictionary), if it has one.
    /// Read before ImagePrep, which writes a JPEG with no metadata.
    init?(imageData: Data) {
        guard let source = CGImageSourceCreateWithData(imageData as CFData, [kCGImageSourceShouldCache: false] as CFDictionary),
              let props = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any],
              let gps = props[kCGImagePropertyGPSDictionary] as? [CFString: Any] else { return nil }
        self.init(gps: gps)
    }

    /// From an ImageIO GPS dictionary: unsigned degrees plus N/S and E/W references.
    init?(gps: [CFString: Any]) {
        func number(_ key: CFString) -> Double? {
            if let n = gps[key] as? NSNumber { return n.doubleValue }
            if let s = gps[key] as? String { return Double(s) }
            return nil
        }
        guard var lat = number(kCGImagePropertyGPSLatitude), var lon = number(kCGImagePropertyGPSLongitude) else { return nil }
        if (gps[kCGImagePropertyGPSLatitudeRef] as? String)?.uppercased() == "S" { lat = -abs(lat) }
        if (gps[kCGImagePropertyGPSLongitudeRef] as? String)?.uppercased() == "W" { lon = -abs(lon) }
        self.init(latitude: lat, longitude: lon)
        guard isValid else { return nil }
    }
}

/// The parts of a reverse-geocoded placemark that a place name is built from. A plain struct so
/// the formatting can be tested without CoreLocation.
struct PlaceFields: Hashable, Sendable {
    var pointOfInterest: String?
    var locality: String?
    var subLocality: String?
    var administrativeArea: String?
    var country: String?
    var isoCountryCode: String?

    init(pointOfInterest: String? = nil, locality: String? = nil, subLocality: String? = nil,
         administrativeArea: String? = nil, country: String? = nil, isoCountryCode: String? = nil) {
        self.pointOfInterest = pointOfInterest
        self.locality = locality
        self.subLocality = subLocality
        self.administrativeArea = administrativeArea
        self.country = country
        self.isoCountryCode = isoCountryCode
    }

    init(_ placemark: CLPlacemark) {
        self.init(pointOfInterest: placemark.areasOfInterest?.first,
                  locality: placemark.locality,
                  subLocality: placemark.subLocality,
                  administrativeArea: placemark.administrativeArea,
                  country: placemark.country,
                  isoCountryCode: placemark.isoCountryCode)
    }
}

enum PlaceName {
    /// A short place name: the point of interest or town, then the state or province, e.g.
    /// "Pismo Beach, California". Outside `homeCountry` (an ISO region code, normally the phone's
    /// locale) the country replaces the state: "Kyoto, Japan". Nil when there's nothing to say.
    static func format(_ f: PlaceFields, homeCountry: String?) -> String? {
        let place = clean(f.pointOfInterest) ?? clean(f.locality) ?? clean(f.subLocality)
        let code = clean(f.isoCountryCode)?.uppercased()
        let abroad = code != nil && homeCountry != nil && code != homeCountry?.uppercased()
        let region: String?
        if abroad {
            region = clean(f.country) ?? clean(f.administrativeArea).map { expandArea($0, country: code) }
        } else {
            region = clean(f.administrativeArea).map { expandArea($0, country: code) } ?? clean(f.country)
        }
        switch (place, region) {
        case let (place?, region?):
            // "Singapore, Singapore" or "Washington, Washington": say it once.
            return place.caseInsensitiveCompare(region) == .orderedSame ? place : "\(place), \(region)"
        case let (place?, nil): return place
        case let (nil, region?): return region
        case (nil, nil): return nil
        }
    }

    /// The phone's home country, for deciding when to name the country instead of the state.
    static var homeCountry: String? {
        Locale.current.region?.identifier
    }

    private static func clean(_ s: String?) -> String? {
        guard let t = s?.trimmingCharacters(in: .whitespacesAndNewlines), !t.isEmpty else { return nil }
        return t
    }

    /// CLGeocoder gives US states, Canadian provinces and Australian states as postal
    /// abbreviations ("CA"); a frame on the wall reads better with the full name.
    static func expandArea(_ area: String, country: String?) -> String {
        let key = area.uppercased()
        switch country?.uppercased() {
        case "US", nil: return usStates[key] ?? area
        case "CA": return canadianProvinces[key] ?? area
        case "AU": return australianStates[key] ?? area
        default: return area
        }
    }

    private static let usStates: [String: String] = [
        "AL": "Alabama", "AK": "Alaska", "AZ": "Arizona", "AR": "Arkansas", "CA": "California", "CO": "Colorado",
        "CT": "Connecticut", "DE": "Delaware", "DC": "Washington, D.C.", "FL": "Florida", "GA": "Georgia", "HI": "Hawaii",
        "ID": "Idaho", "IL": "Illinois", "IN": "Indiana", "IA": "Iowa", "KS": "Kansas", "KY": "Kentucky",
        "LA": "Louisiana", "ME": "Maine", "MD": "Maryland", "MA": "Massachusetts", "MI": "Michigan", "MN": "Minnesota",
        "MS": "Mississippi", "MO": "Missouri", "MT": "Montana", "NE": "Nebraska", "NV": "Nevada", "NH": "New Hampshire",
        "NJ": "New Jersey", "NM": "New Mexico", "NY": "New York", "NC": "North Carolina", "ND": "North Dakota", "OH": "Ohio",
        "OK": "Oklahoma", "OR": "Oregon", "PA": "Pennsylvania", "RI": "Rhode Island", "SC": "South Carolina",
        "SD": "South Dakota", "TN": "Tennessee", "TX": "Texas", "UT": "Utah", "VT": "Vermont", "VA": "Virginia",
        "WA": "Washington", "WV": "West Virginia", "WI": "Wisconsin", "WY": "Wyoming", "PR": "Puerto Rico",
        "GU": "Guam", "VI": "U.S. Virgin Islands", "AS": "American Samoa", "MP": "Northern Mariana Islands",
    ]

    private static let canadianProvinces: [String: String] = [
        "AB": "Alberta", "BC": "British Columbia", "MB": "Manitoba", "NB": "New Brunswick", "NL": "Newfoundland and Labrador",
        "NS": "Nova Scotia", "NT": "Northwest Territories", "NU": "Nunavut", "ON": "Ontario", "PE": "Prince Edward Island",
        "QC": "Quebec", "SK": "Saskatchewan", "YT": "Yukon",
    ]

    private static let australianStates: [String: String] = [
        "ACT": "Australian Capital Territory", "NSW": "New South Wales", "NT": "Northern Territory", "QLD": "Queensland",
        "SA": "South Australia", "TAS": "Tasmania", "VIC": "Victoria", "WA": "Western Australia",
    ]
}

/// Reverse geocoding, behind a protocol so tests don't call Apple's servers.
protocol ReverseGeocoding: Sendable {
    func placeFields(for coordinate: Coordinate) async throws -> PlaceFields?
}

struct AppleGeocoder: ReverseGeocoding {
    func placeFields(for coordinate: Coordinate) async throws -> PlaceFields? {
        let geocoder = CLGeocoder()
        let location = CLLocation(latitude: coordinate.latitude, longitude: coordinate.longitude)
        // Names in the phone's language, which is what the household reads.
        let placemarks = try await geocoder.reverseGeocodeLocation(location, preferredLocale: .current)
        return placemarks.first.map(PlaceFields.init)
    }
}

/// What uploads ask for a place name. `PlaceNamer` is the real one.
protocol PlaceNaming: Sendable {
    func name(for coordinate: Coordinate) async -> String?
}

/// Turns coordinates into place names, one geocode at a time and at most one every
/// `minimumGap` (Apple throttles reverse geocoding to about 50 a minute). Names are cached by
/// rounded coordinate, in memory and in the app group so the app and the share extension share
/// them. A failure or a slow answer gives nil, so an upload never waits long on a place name.
actor PlaceNamer: PlaceNaming {
    static let shared = PlaceNamer()

    private let geocoder: any ReverseGeocoding
    private let defaults: UserDefaults?
    private let homeCountry: String?
    private let minimumGap: Duration
    private let timeout: Duration
    private let clock = ContinuousClock()
    private var memory: [String: String] = [:]
    private var lastRequest: ContinuousClock.Instant?
    /// After Apple says to slow down, skip geocoding until then.
    private var pausedUntil: ContinuousClock.Instant?
    private var inFlight: [String: Task<String?, Never>] = [:]

    private static let cacheKey = "placeNames"
    private static let cacheLimit = 2_000

    init(geocoder: any ReverseGeocoding = AppleGeocoder(),
         defaults: UserDefaults? = UserDefaults(suiteName: ServerConfig.appGroup),
         homeCountry: String? = PlaceName.homeCountry,
         minimumGap: Duration = .milliseconds(1_300),
         timeout: Duration = .seconds(10)) {
        self.geocoder = geocoder
        self.defaults = defaults
        self.homeCountry = homeCountry
        self.minimumGap = minimumGap
        self.timeout = timeout
        self.memory = defaults?.dictionary(forKey: Self.cacheKey) as? [String: String] ?? [:]
    }

    func name(for coordinate: Coordinate) async -> String? {
        guard coordinate.isValid else { return nil }
        let key = coordinate.cacheKey
        if let hit = memory[key] { return hit.isEmpty ? nil : hit }
        if let running = inFlight[key] { return await running.value }
        let task = Task { await self.lookUp(coordinate, key: key) }
        inFlight[key] = task
        let name = await task.value
        inFlight[key] = nil
        return name
    }

    private func lookUp(_ coordinate: Coordinate, key: String) async -> String? {
        if let pausedUntil, clock.now < pausedUntil { return nil }
        if let lastRequest {
            let wait = lastRequest.advanced(by: minimumGap) - clock.now
            if wait > .zero { try? await Task.sleep(for: wait) }
        }
        // Another caller may have filled the cache while this one waited.
        if let hit = memory[key] { return hit.isEmpty ? nil : hit }
        lastRequest = clock.now

        let geocoder = self.geocoder
        let timeout = self.timeout
        let result: Result<PlaceFields?, Error>? = await withTaskGroup(of: Result<PlaceFields?, Error>?.self) { group in
            group.addTask {
                do { return .success(try await geocoder.placeFields(for: coordinate)) } catch { return .failure(error) }
            }
            group.addTask {
                try? await Task.sleep(for: timeout)
                return nil
            }
            let first = await group.next() ?? nil
            group.cancelAll()
            return first
        }

        switch result {
        case .success(let fields):
            let name = fields.flatMap { PlaceName.format($0, homeCountry: homeCountry) }
            remember(name ?? "", for: key) // "" remembers "nowhere nameable" (open sea)
            return name
        case .failure(let error):
            if (error as? CLError)?.code == .network {
                // CLGeocoder reports throttling as a network error. Back off for a minute.
                pausedUntil = clock.now.advanced(by: .seconds(60))
            }
            return nil
        case nil:
            return nil // timed out
        }
    }

    private func remember(_ name: String, for key: String) {
        memory[key] = name
        if memory.count > Self.cacheLimit {
            memory = Dictionary(uniqueKeysWithValues: memory.prefix(Self.cacheLimit / 2).map { ($0.key, $0.value) })
        }
        defaults?.set(memory, forKey: Self.cacheKey)
    }
}
