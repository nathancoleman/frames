import PhotosUI
import SwiftUI

struct FrameDetailView: View {
    let frameID: String
    @Environment(FrameStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @State private var model: FrameModel?
    @State private var picked: [PhotosPickerItem] = []
    @State private var showSettings = false
    @State private var reordering = false

    private let columns = [GridItem(.adaptive(minimum: 104), spacing: 4)]

    var body: some View {
        Group {
            if let model {
                content(model)
            } else {
                ProgressView()
            }
        }
        .navigationTitle(store.frame(frameID)?.name ?? "Frame")
        .task {
            if model == nil { model = FrameModel(frameID: frameID, store: store) }
            await model?.load()
        }
        .onChange(of: store.isOnline(frameID)) { _, online in
            if online { Task { await model?.load() } }
        }
    }

    @ViewBuilder
    private func content(_ model: FrameModel) -> some View {
        ScrollView {
            if let error = model.error {
                Label(error, systemImage: "exclamationmark.triangle.fill")
                    .foregroundStyle(.red)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding()
            }
            if let upload = model.upload {
                ProgressView("Sending \(upload.done) of \(upload.total)…", value: Double(upload.done), total: Double(upload.total))
                    .padding(.horizontal)
            }
            if model.loaded && model.photos.isEmpty && model.error == nil {
                ContentUnavailableView("No photos yet", systemImage: "photo", description: Text("Tap + to send photos to this frame."))
            }
            LazyVGrid(columns: columns, spacing: 4) {
                ForEach(model.photos) { photo in
                    ThumbnailView(frameID: frameID, photo: photo, client: model.client)
                        .overlay(alignment: .bottomTrailing) {
                            if model.status?.currentPhotoId == photo.id {
                                Image(systemName: "play.rectangle.fill")
                                    .padding(6)
                                    .foregroundStyle(.white)
                                    .shadow(radius: 2)
                            }
                        }
                        .contextMenu {
                            Button { Task { await model.display(.show, photo: photo) } } label: {
                                Label("Show Now", systemImage: "play.rectangle")
                            }
                            Button(role: .destructive) { Task { await model.delete(photo) } } label: {
                                Label("Remove from Frame", systemImage: "trash")
                            }
                        }
                }
            }
            .padding(.horizontal, 4)
        }
        .refreshable { await model.load() }
        .safeAreaInset(edge: .bottom) { controls(model) }
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                PhotosPicker(selection: $picked, maxSelectionCount: 50, matching: .images) {
                    Label("Add Photos", systemImage: "plus")
                }
                .disabled(model.upload != nil || model.client == nil)
            }
            ToolbarItem(placement: .secondaryAction) {
                Button { reordering = true } label: { Label("Reorder", systemImage: "arrow.up.arrow.down") }
                    .disabled(model.photos.count < 2)
            }
            ToolbarItem(placement: .secondaryAction) {
                Button { showSettings = true } label: { Label("Frame Settings", systemImage: "gearshape") }
            }
        }
        .onChange(of: picked) { _, items in
            guard !items.isEmpty else { return }
            picked = []
            Task { await model.upload(items) }
        }
        .sheet(isPresented: $showSettings) {
            FrameSettingsView(frameID: frameID, onRemove: { dismiss() })
        }
        .sheet(isPresented: $reordering) {
            ReorderView(model: model)
        }
    }

    private func controls(_ model: FrameModel) -> some View {
        HStack(spacing: 40) {
            Button { Task { await model.display(.previous) } } label: {
                Image(systemName: "backward.fill")
            }
            Button {
                Task { await model.display(model.status?.awake == false ? .wake : .sleep) }
            } label: {
                Image(systemName: model.status?.awake == false ? "sun.max.fill" : "moon.fill")
            }
            Button { Task { await model.display(.next) } } label: {
                Image(systemName: "forward.fill")
            }
        }
        .font(.title2)
        .padding(.vertical, 12)
        .padding(.horizontal, 28)
        .background(.regularMaterial, in: Capsule())
        .disabled(model.client == nil || model.photos.isEmpty)
        .padding(.bottom, 8)
    }
}

struct ThumbnailView: View {
    let frameID: String
    let photo: FramePhoto
    let client: FrameClient?
    @State private var image: UIImage?

    var body: some View {
        Color(.secondarySystemBackground)
            .aspectRatio(1, contentMode: .fit)
            .overlay {
                if let image {
                    Image(uiImage: image).resizable().scaledToFill()
                }
            }
            .clipped()
            .task(id: photo.id) {
                if let cached = ThumbnailCache.shared.image(frameID: frameID, photoID: photo.id) {
                    image = cached
                    return
                }
                guard let client, let data = try? await client.thumbnail(id: photo.id) else { return }
                ThumbnailCache.shared.store(data, frameID: frameID, photoID: photo.id)
                image = ThumbnailCache.shared.image(frameID: frameID, photoID: photo.id)
            }
    }
}

struct ReorderView: View {
    let model: FrameModel
    @Environment(\.dismiss) private var dismiss
    @State private var ids: [String] = []

    var body: some View {
        NavigationStack {
            List {
                ForEach(ids, id: \.self) { id in
                    if let photo = model.photos.first(where: { $0.id == id }) {
                        HStack {
                            ThumbnailView(frameID: model.frameID, photo: photo, client: model.client)
                                .frame(width: 56, height: 56)
                                .clipShape(RoundedRectangle(cornerRadius: 6))
                            Text(Date(timeIntervalSince1970: TimeInterval(photo.addedAt) / 1000), style: .date)
                                .foregroundStyle(.secondary)
                        }
                    }
                }
                .onMove { ids.move(fromOffsets: $0, toOffset: $1) }
            }
            .environment(\.editMode, .constant(.active))
            .navigationTitle("Order")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Cancel") { dismiss() } }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Save") {
                        let order = ids
                        Task { await model.reorder(order) }
                        dismiss()
                    }
                }
            }
            .onAppear { ids = model.photos.map(\.id) }
        }
    }
}
