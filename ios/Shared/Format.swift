import Foundation

/// Plain, short text for times, intervals and counts.
enum Format {
    /// "8:14 PM" today, "Yesterday", or "Dec 3".
    static func whenShort(_ date: Date, now: Date = Date()) -> String {
        let cal = Calendar.current
        if cal.isDate(date, inSameDayAs: now) { return date.formatted(date: .omitted, time: .shortened) }
        if cal.isDateInYesterday(date) { return "Yesterday" }
        if cal.isDate(date, equalTo: now, toGranularity: .year) { return date.formatted(.dateTime.month(.abbreviated).day()) }
        return date.formatted(date: .abbreviated, time: .omitted)
    }

    /// "22:00" → "10:00 PM" in the phone's style.
    static func clock(_ hhmm: String) -> String {
        let parts = hhmm.split(separator: ":").compactMap { Int($0) }
        guard parts.count == 2, let date = Calendar.current.date(from: DateComponents(hour: parts[0], minute: parts[1])) else {
            return hhmm
        }
        return date.formatted(date: .omitted, time: .shortened)
    }

    static func interval(_ seconds: Int) -> String {
        switch seconds {
        case ..<60: "\(seconds) s"
        case 3600...: seconds % 3600 == 0 ? "\(seconds / 3600) hr" : "\(seconds / 60) min"
        default: seconds % 60 == 0 ? "\(seconds / 60) min" : "\(seconds) s"
        }
    }

    static func photos(_ n: Int) -> String {
        n == 1 ? "1 photo" : "\(n) photos"
    }

    /// "Kitchen", "Kitchen and Hallway", "Kitchen, Hallway and Den".
    static func list(_ names: [String]) -> String {
        names.formatted(.list(type: .and))
    }
}

extension String {
    var nonEmpty: String? { isEmpty ? nil : self }
}
