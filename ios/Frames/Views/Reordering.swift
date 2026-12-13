import SwiftUI
import UniformTypeIdentifiers

/// Drag-to-reorder with live reflow: as a dragged item passes over another, the list moves under
/// it; on drop the new order is saved (and put back if the server says no).
@MainActor
@Observable
final class ReorderSession {
    private(set) var dragging: String?
    /// Bumped on pickup and drop, for haptics.
    private(set) var pickups = 0
    private(set) var drops = 0
    @ObservationIgnored private var commit: (() async -> Void)?

    func begin(_ id: String, commit: @escaping () async -> Void) {
        if dragging != nil { finish() }
        dragging = id
        pickups += 1
        self.commit = commit
    }

    func finish() {
        guard dragging != nil else { return }
        dragging = nil
        drops += 1
        let commit = self.commit
        self.commit = nil
        Task { await commit?() }
    }
}

private struct ReorderDropDelegate: DropDelegate {
    let target: String
    let session: ReorderSession
    let move: (String, String) -> Void

    func dropEntered(info: DropInfo) {
        guard let dragging = session.dragging, dragging != target else { return }
        withAnimation(.snappy) { move(dragging, target) }
    }

    func dropUpdated(info: DropInfo) -> DropProposal? { DropProposal(operation: .move) }

    func performDrop(info: DropInfo) -> Bool {
        session.finish()
        return true
    }
}

private struct ReorderEndDelegate: DropDelegate {
    let session: ReorderSession
    func dropUpdated(info: DropInfo) -> DropProposal? { DropProposal(operation: .move) }
    func performDrop(info: DropInfo) -> Bool {
        session.finish()
        return true
    }
}

extension View {
    /// Makes this item draggable within a reorderable collection.
    func reorderable(id: String, session: ReorderSession, enabled: Bool = true,
                     begin: @escaping () -> (() async -> Void),
                     move: @escaping (String, String) -> Void) -> some View {
        self
            .opacity(session.dragging == id ? 0.35 : 1)
            .scaleEffect(session.dragging == id ? 0.96 : 1)
            .animation(.snappy, value: session.dragging)
            .onDrag {
                guard enabled else { return NSItemProvider() }
                session.begin(id, commit: begin())
                return NSItemProvider(object: id as NSString)
            }
            .onDrop(of: [UTType.text], delegate: ReorderDropDelegate(target: id, session: session, move: move))
    }

    /// Catches drops that land between items, so the order is still saved.
    func reorderContainer(_ session: ReorderSession) -> some View {
        self
            .onDrop(of: [UTType.text], delegate: ReorderEndDelegate(session: session))
            .sensoryFeedback(.impact(weight: .medium), trigger: session.pickups)
            .sensoryFeedback(.impact(weight: .light), trigger: session.drops)
    }
}
