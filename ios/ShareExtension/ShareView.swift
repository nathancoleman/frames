import SwiftUI

struct ShareView: View {
    @Bindable var model: ShareModel

    var body: some View {
        NavigationStack {
            content
                .navigationTitle("Send to a frame")
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    if !isFinished {
                        ToolbarItem(placement: .cancellationAction) {
                            Button("Cancel") { model.cancel() }
                        }
                    }
                    ToolbarItem(placement: .status) {
                        Text(Format.photos(model.photoCount)).font(.footnote).foregroundStyle(.secondary)
                    }
                }
        }
        .task { await model.load() }
    }

    private var isFinished: Bool {
        if case .sent = model.state { return true }
        return false
    }

    @ViewBuilder
    private var content: some View {
        switch model.state {
        case .loading:
            ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
        case .signedOut:
            ContentUnavailableView("Sign in to Frames first",
                                   systemImage: "person.crop.circle.badge.exclamationmark",
                                   description: Text("Open the Frames app and sign in, then share again."))
        case .failed(let message):
            ContentUnavailableView {
                Label("Couldn't send", systemImage: "exclamationmark.triangle")
            } description: {
                Text(message)
            } actions: {
                Button("Try again") { Task { await model.load() } }
            }
        case .ready, .sending:
            picker
        case let .sent(album, shownOn, frames):
            sent(album: album, shownOn: shownOn, frames: frames)
        }
    }

    private var sending: (done: Int, total: Int)? {
        if case let .sending(done, total) = model.state { return (done, total) }
        return nil
    }

    private var picker: some View {
        Form {
            Section("Album") {
                if model.albums.isEmpty {
                    Text("Make an album in the Frames app first.").foregroundStyle(.secondary)
                }
                ForEach(model.albums) { album in
                    let selected = model.selectedAlbumId == album.id
                    Button {
                        model.selectedAlbumId = album.id
                    } label: {
                        HStack(spacing: 12) {
                            ShareAlbumCover(photoId: album.previewPhotoIds.first ?? album.coverPhotoId)
                            Text(album.name).font(Theme.heading(.headline)).foregroundStyle(Theme.ink)
                            Spacer()
                            let frames = model.frameNames(for: album)
                            Text(frames.isEmpty ? "No frame" : frames.joined(separator: ", "))
                                .font(.footnote)
                                .foregroundStyle(Theme.secondary)
                                .lineLimit(1)
                            Image(systemName: selected ? "checkmark.circle.fill" : "circle")
                                .font(.title3)
                                .foregroundStyle(selected ? Theme.accent : Color(.tertiaryLabel))
                                .contentTransition(.symbolEffect(.replace))
                        }
                    }
                    .accessibilityAddTraits(selected ? .isSelected : [])
                }
            }
            Section {
                TextField("Add a caption", text: $model.caption, axis: .vertical)
                    .lineLimit(1...4)
                    .onChange(of: model.caption) { _, text in
                        if text.contains("\n") { model.caption = text.replacingOccurrences(of: "\n", with: " ") }
                        if model.caption.count > Caption.maxLength { model.caption = String(model.caption.prefix(Caption.maxLength)) }
                    }
            } header: {
                Text("Caption")
            } footer: {
                HStack(alignment: .firstTextBaseline) {
                    Text(model.photoCount > 1 ? "Optional. Goes on every photo. Places are added from each photo's location."
                                              : "Optional. The place is added from the photo's location.")
                    Spacer()
                    if !model.caption.isEmpty {
                        Text("\(model.caption.count)/\(Caption.maxLength)").monospacedDigit()
                    }
                }
            }
            Section {
                Toggle("Show on the frames now", isOn: $model.showNow)
                    .disabled(model.showOnFrame == nil)
            } footer: {
                if model.selectedAlbumId != nil, model.showOnFrame == nil {
                    Text("This album isn't on a frame yet.")
                } else if let frame = model.showOnFrame, model.showNow {
                    Text("\(frame.name) shows \(model.photoCount == 1 ? "it" : "the first one") right away.")
                }
            }
            Section {
                if let sending {
                    VStack(alignment: .leading, spacing: 6) {
                        ProgressView(value: Double(sending.done), total: Double(max(sending.total, 1)))
                        Text("Sending \(min(sending.done + 1, sending.total)) of \(sending.total)")
                            .font(.footnote)
                            .foregroundStyle(.secondary)
                            .monospacedDigit()
                    }
                } else {
                    Button {
                        Task { await model.send() }
                    } label: {
                        Text("Send").font(.body.weight(.semibold)).frame(maxWidth: .infinity)
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.large)
                    .disabled(model.selectedAlbumId == nil || model.photoCount == 0)
                    .listRowBackground(Color.clear)
                    .listRowInsets(EdgeInsets())
                }
            }
        }
        .disabled(sending != nil)
        .scrollContentBackground(.hidden)
        .paperBackground()
        .sensoryFeedback(.selection, trigger: model.selectedAlbumId)
    }

    private func sent(album: String, shownOn: String?, frames: [String]) -> some View {
        VStack(spacing: 10) {
            Image(systemName: "checkmark.circle")
                .font(.system(size: 44))
                .foregroundStyle(Theme.online)
                .symbolEffect(.bounce, value: album)
                .accessibilityHidden(true)
            Text("Sent to \(album)").font(Theme.heading(.title2))
            Group {
                if let shownOn {
                    Text("Showing now on \(shownOn).")
                } else if !frames.isEmpty {
                    Text("It joins the photos on \(Format.list(frames)).")
                } else {
                    Text("Pick this album on a frame to show it.")
                }
            }
            .font(.subheadline)
            .foregroundStyle(.secondary)
            Button("Done") { model.done() }
                .buttonStyle(.bordered)
                .padding(.top, 8)
        }
        .multilineTextAlignment(.center)
        .padding(28)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .paperBackground()
        .sensoryFeedback(.success, trigger: album)
    }
}

private struct ShareAlbumCover: View {
    let photoId: String?

    var body: some View {
        RemoteImage(photoId: photoId)
            .frame(width: 44, height: 44)
            .clipShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
    }
}
