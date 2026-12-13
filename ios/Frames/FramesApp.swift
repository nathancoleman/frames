import SwiftUI

@main
struct FramesApp: App {
    @State private var store = FrameStore()
    @Environment(\.scenePhase) private var scenePhase

    var body: some Scene {
        WindowGroup {
            FramesListView()
                .environment(store)
                .onChange(of: scenePhase, initial: true) { _, phase in
                    if phase == .active { store.discovery.restart() } else if phase == .background { store.discovery.stop() }
                }
        }
    }
}
