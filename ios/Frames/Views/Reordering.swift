import SwiftUI
import UniformTypeIdentifiers

/// Drag-to-reorder with live reflow: as a dragged item passes over another, the list moves under
/// it; on drop the new order is saved (and put back if the server says no).
///
/// SwiftUI's `onDrag` runs when a press lifts an item, including a long press that opens the
/// context menu instead, and nothing reports a drag that's cancelled. So an item only counts as
/// dragged once a drop target sees it, and any way the drag can end clears it: a drop, leaving the
/// list, or the list going away. Otherwise an item can stay dimmed for good.
@MainActor
@Observable
final class ReorderSession {
    private(set) var dragging: String?
    /// Bumped on pickup and drop, for haptics.
    private(set) var pickups = 0
    private(set) var drops = 0
    @ObservationIgnored private var lifted: (id: String, commit: () async -> Void)?
    @ObservationIgnored private var commit: (() async -> Void)?
    @ObservationIgnored private var seen = 0

    /// An item was lifted; it may or may not turn into a drag.
    func lift(_ id: String, commit: @escaping () async -> Void) {
        finish()
        lifted = (id, commit)
    }

    /// A drop target saw the lifted item, so it's really being dragged.
    func sawDrag() {
        seen += 1
        guard dragging == nil, let lifted else { return }
        self.lifted = nil
        dragging = lifted.id
        commit = lifted.commit
        pickups += 1
    }

    /// The drag left a drop target. Moving onto an item inside the list can look the same, so
    /// it only ends the drag if no target sees it again soon after.
    func left() {
        let at = seen
        Task {
            try? await Task.sleep(for: .milliseconds(400))
            if seen == at { finish() }
        }
    }

    /// The drag ended, however it ended: saves the order it left behind.
    func finish() {
        lifted = nil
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
        session.sawDrag()
        guard let dragging = session.dragging, dragging != target else { return }
        withAnimation(.snappy) { move(dragging, target) }
    }

    func dropUpdated(info: DropInfo) -> DropProposal? {
        session.sawDrag()
        return DropProposal(operation: .move)
    }

    func performDrop(info: DropInfo) -> Bool {
        session.finish()
        return true
    }
}

private struct ReorderEndDelegate: DropDelegate {
    let session: ReorderSession
    func dropEntered(info: DropInfo) { session.sawDrag() }
    func dropUpdated(info: DropInfo) -> DropProposal? {
        session.sawDrag()
        return DropProposal(operation: .move)
    }
    /// Dragged off the list: a drop out there never reaches us.
    func dropExited(info: DropInfo) { session.left() }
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
                session.lift(id, commit: begin())
                return NSItemProvider(object: id as NSString)
            }
            .onDrop(of: [UTType.text], delegate: ReorderDropDelegate(target: id, session: session, move: move))
    }

    /// Catches drops that land between items, so the order is still saved.
    func reorderContainer(_ session: ReorderSession) -> some View {
        self
            .onDrop(of: [UTType.text], delegate: ReorderEndDelegate(session: session))
            .onDisappear { session.finish() }
            .sensoryFeedback(.impact(weight: .medium), trigger: session.pickups)
            .sensoryFeedback(.impact(weight: .light), trigger: session.drops)
    }
}
