import SwiftUI

struct RootView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        @Bindable var model = model
        Group {
            if model.isSignedIn {
                MainTabs()
                    .transition(.opacity)
            } else {
                SignInView()
                    .transition(.opacity)
            }
        }
        .animation(.easeInOut(duration: 0.3), value: model.isSignedIn)
        .tint(Theme.accent)
        .sensoryFeedback(trigger: model.alert) { _, new in new == nil ? nil : .error }
        .alert(model.alert ?? "", isPresented: Binding(get: { model.alert != nil }, set: { if !$0 { model.alert = nil } })) {
            Button("OK", role: .cancel) {}
        }
    }
}

struct MainTabs: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var scenePhase

    var body: some View {
        @Bindable var model = model
        TabView(selection: $model.selectedTab) {
            Tab("Frames", systemImage: "photo.on.rectangle", value: AppModel.Tab.frames) {
                NavigationStack(path: $model.framesPath) {
                    FramesListView()
                }
            }
            Tab("Albums", systemImage: "photo.stack", value: AppModel.Tab.albums) {
                NavigationStack(path: $model.albumsPath) {
                    AlbumsView()
                        .navigationDestination(for: AlbumRoute.self) { AlbumDetailView(albumId: $0.id) }
                }
            }
            Tab("Settings", systemImage: "gearshape", value: AppModel.Tab.settings) {
                NavigationStack {
                    SettingsView()
                }
            }
        }
        .task { await model.didSignIn() }
        .onChange(of: scenePhase) { old, phase in
            // Coming back to the app: catch up on frames and send new shared-album photos.
            guard phase == .active, old == .background else { return }
            Task {
                await model.refreshFrames()
                await model.refreshAlbums()
                await model.syncSharedAlbums()
            }
        }
    }
}
