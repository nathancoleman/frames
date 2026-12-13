import SwiftUI

struct FramesListView: View {
    @Environment(FrameStore.self) private var store
    @State private var adding = false

    var body: some View {
        NavigationStack {
            Group {
                if store.frames.isEmpty {
                    ContentUnavailableView {
                        Label("No frames yet", systemImage: "photo.on.rectangle")
                    } description: {
                        Text("Plug in a frame. When it shows a code, add it here.")
                    } actions: {
                        Button("Add Frame") { adding = true }
                            .buttonStyle(.borderedProminent)
                    }
                } else {
                    List(store.frames) { frame in
                        NavigationLink(value: frame.id) {
                            HStack(spacing: 12) {
                                Image(systemName: "photo.on.rectangle")
                                    .font(.title2)
                                    .foregroundStyle(.secondary)
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(frame.name).font(.headline)
                                    Text(store.isOnline(frame.id) ? "On this network" : "Not found on this network")
                                        .font(.subheadline)
                                        .foregroundStyle(store.isOnline(frame.id) ? .green : .secondary)
                                }
                            }
                            .padding(.vertical, 4)
                        }
                    }
                }
            }
            .navigationTitle("Frames")
            .navigationDestination(for: String.self) { id in
                FrameDetailView(frameID: id)
            }
            .toolbar {
                ToolbarItem(placement: .primaryAction) {
                    Button { adding = true } label: { Label("Add Frame", systemImage: "plus") }
                }
            }
            .sheet(isPresented: $adding) {
                AddFrameView()
            }
        }
    }
}
