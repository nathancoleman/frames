import Foundation

/// Pure helpers for drag-to-reorder and multi-select moves. The result is also the `ids` payload
/// for the `PUT …/order` endpoints, which take every id once, in the new order.
enum Reorder {
    /// Moves `id` into `target`'s place: before it when moving up, after it when moving down. This
    /// is the live reflow while a drag passes over other items.
    static func move<ID: Hashable>(_ ids: [ID], _ id: ID, to target: ID) -> [ID] {
        guard id != target, let from = ids.firstIndex(of: id), let to = ids.firstIndex(of: target) else { return ids }
        var out = ids
        out.remove(at: from)
        out.insert(id, at: to)
        return out
    }

    /// Puts the selected ids first, keeping their order and the order of the rest.
    static func moveToFront<ID: Hashable>(_ ids: [ID], selected: Set<ID>) -> [ID] {
        ids.filter { selected.contains($0) } + ids.filter { !selected.contains($0) }
    }

    /// Sorts `items` into `order`. Items missing from `order` keep their place at the end.
    static func apply<T: Identifiable>(_ order: [T.ID], to items: [T]) -> [T] {
        let rank = Dictionary(order.enumerated().map { ($1, $0) }, uniquingKeysWith: { a, _ in a })
        return items.enumerated()
            .sorted { (rank[$0.element.id] ?? order.count + $0.offset, $0.offset) < (rank[$1.element.id] ?? order.count + $1.offset, $1.offset) }
            .map(\.element)
    }
}
