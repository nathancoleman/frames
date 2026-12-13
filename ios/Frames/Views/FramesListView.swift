import SwiftUI

struct FramesListView: View {
    @Environment(AppModel.self) private var model
    @Namespace private var zoom
    @State private var addingFrame = false
    @State private var reorder = ReorderSession()
    @State private var renaming: Frame?
    @State private var newName = ""
    @State private var removing: Frame?
    @State private var commandSent = 0

    var body: some View {
        ScrollView {
            LazyVStack(spacing: 16) {
                if !model.framesLoaded {
                    ForEach(0..<2, id: \.self) { _ in SkeletonCard() }
                }
                ForEach(model.frames) { frame in
                    NavigationLink(value: FrameRoute(id: frame.id)) {
                        FrameCard(frame: frame)
                    }
                    .buttonStyle(CardButtonStyle())
                    .matchedTransitionSource(id: frame.id, in: zoom)
                    .contextMenu { menu(frame) } preview: {
                        FrameCard(frame: frame)
                            .frame(width: 360)
                            .environment(\.images, model.images)
                    }
                    .reorderable(id: frame.id, session: reorder) {
                        let previous = model.frames
                        return { await model.saveFrameOrder(previous: previous) }
                    } move: { id, target in
                        model.moveFrame(id, over: target)
                    }
                }
            }
            .padding(.horizontal, 16)
            .animation(.snappy, value: model.frames.map(\.id))
            if model.frames.count > 1 {
                Text("Press and hold a frame for quick controls, or drag to reorder.")
                    .font(.footnote)
                    .foregroundStyle(Theme.secondary)
                    .multilineTextAlignment(.center)
                    .padding(.horizontal, 32)
                    .padding(.top, 4)
            }
            Color.clear.frame(height: 24)
        }
        .reorderContainer(reorder)
        .overlay {
            if model.framesLoaded && model.frames.isEmpty {
                EmptyState(symbol: "qrcode", title: "No frames yet",
                           message: "Plug in a frame. When it shows “Set up this frame”, add it here.",
                           action: "Add a frame") { addingFrame = true }
            }
        }
        .paperBackground()
        .navigationTitle("Frames")
        .navigationDestination(for: FrameRoute.self) { route in
            FrameDetailView(frameId: route.id)
                .navigationTransition(.zoom(sourceID: route.id, in: zoom))
        }
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Button { addingFrame = true } label: { Label("Add a frame", systemImage: "plus") }
            }
        }
        .refreshable {
            async let frames: Void = model.refreshFrames()
            async let albums: Void = model.refreshAlbums()
            _ = await (frames, albums)
        }
        .sensoryFeedback(.impact(weight: .light), trigger: commandSent)
        .sheet(isPresented: $addingFrame) {
            AddFrameView { frame in
                model.upsert(frame)
                Task {
                    try? await Task.sleep(for: .milliseconds(450))
                    model.framesPath.append(FrameRoute(id: frame.id))
                }
            }
        }
        .alert("Rename frame", isPresented: Binding(get: { renaming != nil }, set: { if !$0 { renaming = nil } })) {
            TextField("Frame name", text: $newName)
            Button("Cancel", role: .cancel) {}
            Button("Save") {
                let clean = newName.trimmingCharacters(in: .whitespacesAndNewlines)
                if let frame = renaming, !clean.isEmpty, clean != frame.name {
                    Task { await model.update(frame.id, FramePatch(name: clean)) { $0.name = clean } }
                }
            }
        }
        .confirmationDialog("Remove \(removing?.name ?? "this frame")?", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }), titleVisibility: .visible) {
            Button("Remove frame", role: .destructive) {
                if let frame = removing { Task { _ = await model.removeFrame(frame.id) } }
            }
        } message: {
            Text("The frame forgets its photos and shows its setup screen. You can add it again by scanning its code.")
        }
    }

    @ViewBuilder
    private func menu(_ frame: Frame) -> some View {
        Group {
            Button { commandSent += 1; Task { await model.step(frame.id, forward: true) } } label: {
                Label("Next photo", systemImage: "forward.fill")
            }
            Button { commandSent += 1; Task { await model.step(frame.id, forward: false) } } label: {
                Label("Previous photo", systemImage: "backward.fill")
            }
            Button { commandSent += 1; Task { await model.command(frame.id, frame.awake ? .sleep : .wake) } } label: {
                Label(frame.awake ? "Sleep" : "Wake", systemImage: frame.awake ? "moon.fill" : "sun.max.fill")
            }
        }
        .disabled(!frame.online)
        Button { newName = frame.name; renaming = frame } label: {
            Label("Rename", systemImage: "pencil")
        }
        Divider()
        Button(role: .destructive) { removing = frame } label: {
            Label("Remove frame", systemImage: "trash")
        }
    }
}

/// One frame: its photo blurred behind a sharp preview in a black bezel, name and status below.
struct FrameCard: View {
    let frame: Frame

    var body: some View {
        ZStack(alignment: .bottomLeading) {
            AmbientBackground(photoId: frame.visiblePhotoId)
            FramedPreview(frame: frame)
                .padding(.top, 26)
                .padding(.bottom, 74)
                .padding(.horizontal, 40)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            LinearGradient(colors: [.clear, .black.opacity(0.45)], startPoint: .center, endPoint: .bottom)
                .allowsHitTesting(false)
            VStack(alignment: .leading, spacing: 6) {
                Text(frame.name)
                    .font(Theme.heading(.title2))
                    .foregroundStyle(.white)
                    .lineLimit(1)
                StatusPill(status: frame.status)
            }
            .padding(16)
        }
        .frame(height: 300)
        .clipShape(RoundedRectangle(cornerRadius: 28, style: .continuous))
        .contentShape(.contextMenuPreview, RoundedRectangle(cornerRadius: 28, style: .continuous))
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("\(frame.name), \(frame.status.label)")
        .accessibilityAddTraits(.isButton)
    }
}

/// A card-shaped placeholder that shimmers while frames load.
private struct SkeletonCard: View {
    var body: some View {
        RoundedRectangle(cornerRadius: 28, style: .continuous)
            .fill(Theme.fill)
            .frame(height: 300)
            .shimmering()
            .accessibilityHidden(true)
    }
}

/// Presses in slightly, like a physical card.
struct CardButtonStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .scaleEffect(configuration.isPressed ? 0.97 : 1)
            .animation(.snappy(duration: 0.2), value: configuration.isPressed)
    }
}

#if DEBUG
#Preview("Frames") {
    let model = AppModel.sample()
    return NavigationStack { FramesListView() }
        .environment(model)
        .environment(\.images, model.images)
        .tint(Theme.accent)
}
#endif
