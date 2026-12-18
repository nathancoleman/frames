import SwiftUI

struct FrameDetailView: View {
    let frameId: String

    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @Namespace private var photoZoom
    @State private var events: [FrameEvent] = []
    @State private var eventsLoaded = false
    @State private var renaming = false
    @State private var newName = ""
    @State private var confirmingRemove = false
    @State private var swipe: CGFloat = 0
    @State private var commands = 0
    @State private var viewing: PhotoSelection?
    @State private var editingCaption: CaptionTarget?
    @State private var brightnessDrag: Double?

    /// The same choices as the frame's touch controls.
    static let intervals = [30, 60, 300, 900, 3600]

    var body: some View {
        if let frame = model.frame(frameId) {
            content(frame)
        } else {
            EmptyState(symbol: "photo.on.rectangle", title: "This frame was removed", message: "It's no longer in your home.")
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .paperBackground()
        }
    }

    private func content(_ frame: Frame) -> some View {
        ScrollView {
            VStack(spacing: 0) {
                hero(frame)
                VStack(alignment: .leading, spacing: 24) {
                    upNext(frame)
                    albums(frame)
                    display(frame)
                    activity
                    Button(role: .destructive) { confirmingRemove = true } label: {
                        Text("Remove frame")
                            .font(.body.weight(.semibold))
                            .frame(maxWidth: .infinity, minHeight: 50)
                            .background(Theme.card, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
                    }
                    .foregroundStyle(Theme.offline)
                }
                .padding(.horizontal, 16)
                .padding(.top, 20)
                .padding(.bottom, 32)
            }
        }
        .paperBackground()
        .toolbarBackground(.hidden, for: .navigationBar)
        .navigationBarTitleDisplayMode(.inline)
        .refreshable { await reload() }
        .sensoryFeedback(.impact(weight: .light), trigger: commands)
        .task(id: frameId) {
            await reload()
            // Keep the status and preview current while this screen is open.
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(10))
                if Task.isCancelled { break }
                await reload()
            }
        }
        .alert("Rename frame", isPresented: $renaming) {
            TextField("Frame name", text: $newName)
            Button("Cancel", role: .cancel) {}
            Button("Save") { saveName(frame) }
        }
        .confirmationDialog("Remove \(frame.name)?", isPresented: $confirmingRemove, titleVisibility: .visible) {
            Button("Remove frame", role: .destructive) {
                Task { if await model.removeFrame(frameId) { dismiss() } }
            }
        } message: {
            Text("The frame forgets its photos and shows its setup screen. You can add it again by scanning its code.")
        }
        .sheet(item: $editingCaption) { target in
            CaptionEditor(target)
        }
        .fullScreenCover(item: $viewing) { selection in
            PhotoViewer(albumId: selection.albumId, startId: selection.id)
                .navigationTransition(.zoom(sourceID: selection.id, in: photoZoom))
        }
    }

    // MARK: Hero

    private func hero(_ frame: Frame) -> some View {
        VStack(spacing: 18) {
            FramedPreview(frame: frame, size: .large, photoOffset: swipe, caption: model.captionShown(on: frame))
                .frame(maxHeight: frame.isPortrait ? 330 : 250)
                .padding(.horizontal, 36)
                .offset(x: swipe * 0.15)
                .matchedTransitionSource(id: frame.current?.photoId ?? "none", in: photoZoom)
                .gesture(swipeGesture(frame))
                .onTapGesture { openCurrent(frame) }
                .accessibilityAction(named: "Next photo") { step(frame, forward: true) }
                .accessibilityAction(named: "Previous photo") { step(frame, forward: false) }
                .accessibilityHint("Swipe left or right with one finger on the frame to change the photo. Tap to view it.")

            Button {
                newName = frame.name
                renaming = true
            } label: {
                VStack(spacing: 6) {
                    Text(frame.name)
                        .font(Theme.heading(.largeTitle))
                        .foregroundStyle(.white)
                        .multilineTextAlignment(.center)
                    StatusPill(status: frame.status)
                }
            }
            .buttonStyle(.plain)
            .accessibilityLabel("\(frame.name), \(frame.status.label)")
            .accessibilityHint("Renames the frame")

            controls(frame)
        }
        .padding(.top, 8)
        .padding(.bottom, 24)
        .frame(maxWidth: .infinity)
        .background(alignment: .top) {
            AmbientBackground(photoId: frame.visiblePhotoId, dim: 0.4)
                .padding(.top, -400)
        }
    }

    private func swipeGesture(_ frame: Frame) -> some Gesture {
        DragGesture(minimumDistance: 12)
            .onChanged { value in
                guard frame.online, abs(value.translation.width) > abs(value.translation.height) else { return }
                swipe = value.translation.width
            }
            .onEnded { value in
                let dx = value.translation.width
                withAnimation(.snappy) { swipe = 0 }
                guard frame.online, abs(dx) > 60 || abs(value.predictedEndTranslation.width) > 200 else { return }
                step(frame, forward: dx < 0)
            }
    }

    private func step(_ frame: Frame, forward: Bool) {
        commands += 1
        Task { await model.step(frame.id, forward: forward) }
    }

    private func openCurrent(_ frame: Frame) {
        guard let current = frame.current, frame.visiblePhotoId != nil else { return }
        let albumId = current.albumId ?? model.photos.first { $0.value.contains { $0.id == current.photoId } }?.key
        guard let albumId else { return }
        viewing = PhotoSelection(id: current.photoId, albumId: albumId)
    }

    private func controls(_ frame: Frame) -> some View {
        HStack(spacing: 10) {
            glassButton("Previous photo", symbol: "backward.fill") { step(frame, forward: false) }
            glassButton(frame.paused ? "Resume slideshow" : "Pause on this photo",
                        symbol: frame.paused ? "play.fill" : "pause.fill") {
                commands += 1
                Task { await model.setPaused(frame.id, !frame.paused) }
            }
            Button {
                commands += 1
                Task { await model.command(frame.id, frame.awake ? .sleep : .wake) }
            } label: {
                Label(frame.awake ? "Sleep" : "Wake", systemImage: frame.awake ? "moon.fill" : "sun.max.fill")
                    .font(.body.weight(.semibold))
                    .contentTransition(.symbolEffect(.replace))
                    .padding(.horizontal, 16)
                    .frame(minWidth: 96, minHeight: 50)
                    .glass(in: Capsule())
            }
            glassButton("Next photo", symbol: "forward.fill") { step(frame, forward: true) }
            Menu {
                Button("Hide this photo", systemImage: "eye.slash") {
                    commands += 1
                    Task { await model.hideCurrent(frame.id) }
                }
                .disabled(frame.current == nil)
            } label: {
                Image(systemName: "ellipsis")
                    .font(.title3)
                    .frame(width: 50, height: 50)
                    .glass(in: Circle())
            }
            .accessibilityLabel("More")
        }
        .buttonStyle(.plain)
        .foregroundStyle(.white)
        .disabled(!frame.online)
        .opacity(frame.online ? 1 : 0.5)
    }

    private func glassButton(_ label: String, symbol: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Image(systemName: symbol)
                .font(.title3)
                .frame(width: 50, height: 50)
                .glass(in: Circle())
        }
        .accessibilityLabel(label)
    }

    // MARK: Sections

    @ViewBuilder
    private func upNext(_ frame: Frame) -> some View {
        let next = model.upNext(for: frame)
        if !next.isEmpty {
            VStack(alignment: .leading, spacing: 10) {
                SectionHeading("Up next", detail: frame.online ? "Tap to show now" : nil)
                ScrollView(.horizontal) {
                    LazyHStack(spacing: 8) {
                        ForEach(next, id: \.photoId) { item in
                            Button {
                                commands += 1
                                Task { await model.show(item.photoId, albumId: item.albumId ?? "", on: frame.id) }
                            } label: {
                                RemoteImage(photoId: item.photoId)
                                    .frame(width: 72, height: 72)
                                    .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                            }
                            .buttonStyle(CardButtonStyle())
                            .matchedTransitionSource(id: item.photoId, in: photoZoom)
                            .disabled(!frame.online)
                            .contextMenu {
                                Button {
                                    Task { await model.show(item.photoId, albumId: item.albumId ?? "", on: frame.id) }
                                } label: { Label("Show now", systemImage: "photo.on.rectangle") }
                                    .disabled(!frame.online)
                                Button {
                                    if let albumId = item.albumId { viewing = PhotoSelection(id: item.photoId, albumId: albumId) }
                                } label: { Label("View photo", systemImage: "arrow.up.left.and.arrow.down.right") }
                                if let albumId = item.albumId {
                                    Button {
                                        editingCaption = CaptionTarget(photoId: item.photoId, albumId: albumId)
                                    } label: { Label("Edit photo", systemImage: "slider.horizontal.3") }
                                }
                            }
                            .accessibilityLabel("Show this photo now")
                        }
                    }
                    .padding(.horizontal, 4)
                }
                .scrollIndicators(.hidden)
                .frame(height: 76)
                .padding(.horizontal, -4)
                .animation(.snappy, value: next.map(\.photoId))
            }
        }
    }

    private func albums(_ frame: Frame) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            SectionHeading("On this frame")
            if model.albums.isEmpty {
                Text("Make an album in the Albums tab, then pick it here.")
                    .foregroundStyle(Theme.secondary)
                    .card()
            } else {
                ScrollView(.horizontal) {
                    LazyHStack(alignment: .top, spacing: 12) {
                        ForEach(model.albums) { album in
                            AlbumChoice(album: album, photos: model.photos[album.id], selected: frame.albumIds.contains(album.id)) {
                                Task { await model.setAlbum(album.id, on: frame.id, !frame.albumIds.contains(album.id)) }
                            }
                        }
                    }
                    .padding(.horizontal, 4)
                }
                .scrollIndicators(.hidden)
                .padding(.horizontal, -4)
            }
        }
    }

    private func display(_ frame: Frame) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            SectionHeading("Display")
            VStack(alignment: .leading, spacing: 16) {
                VStack(alignment: .leading, spacing: 8) {
                    Text("Orientation").font(.subheadline).foregroundStyle(Theme.secondary)
                    ChoiceControl(
                        options: frame.hasMotionSensor || frame.orientation == .auto ? Orientation.allCases : [.landscape, .portrait],
                        selection: Binding(get: { frame.orientation }, set: { value in
                            Task { await model.update(frame.id, FramePatch(orientation: value)) { $0.orientation = value } }
                        }),
                        label: \.label,
                        glyph: { AnyView(OrientationGlyph(orientation: $0)) }
                    )
                }
                VStack(alignment: .leading, spacing: 8) {
                    Text("Next photo every").font(.subheadline).foregroundStyle(Theme.secondary)
                    ChoiceControl(
                        options: Self.intervals.contains(frame.intervalSeconds) ? Self.intervals : (Self.intervals + [frame.intervalSeconds]).sorted(),
                        selection: Binding(get: { frame.intervalSeconds }, set: { value in
                            Task { await model.update(frame.id, FramePatch(intervalSeconds: value)) { $0.intervalSeconds = value } }
                        }),
                        label: Format.interval
                    )
                }
                Divider().overlay(Theme.hairline)
                Toggle(isOn: Binding(get: { frame.nightOff != nil }, set: { on in
                    let value: NightOff? = on ? .standard : nil
                    Task { await model.update(frame.id, FramePatch(nightOff: .some(value))) { $0.nightOff = value } }
                })) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("Off at night").foregroundStyle(Theme.ink)
                        let night = frame.nightOff ?? .standard
                        Text("\(Format.clock(night.start)) to \(Format.clock(night.end))")
                            .font(.footnote)
                            .foregroundStyle(Theme.secondary)
                    }
                }
                .tint(Theme.accent)
                .sensoryFeedback(.selection, trigger: frame.nightOff != nil)
                if let night = frame.nightOff {
                    VStack(spacing: 8) {
                        nightTime("Turns off at", night.start, frame) { NightOff(start: $0, end: night.end) }
                        nightTime("Turns back on at", night.end, frame) { NightOff(start: night.start, end: $0) }
                    }
                    .transition(.opacity.combined(with: .move(edge: .top)))
                }
                Divider().overlay(Theme.hairline)
                VStack(alignment: .leading, spacing: 6) {
                    HStack {
                        Text("Brightness").foregroundStyle(Theme.ink)
                        Spacer()
                        Text("\(Int(brightnessDrag ?? Double(frame.brightness)))%")
                            .monospacedDigit()
                            .foregroundStyle(Theme.secondary)
                    }
                    HStack(spacing: 10) {
                        Image(systemName: "sun.min").foregroundStyle(Theme.secondary)
                        Slider(value: Binding(get: { brightnessDrag ?? Double(frame.brightness) },
                                              set: { brightnessDrag = $0 }),
                               in: 10...100, step: 10) { editing in
                            guard !editing, let value = brightnessDrag.map(Int.init) else { return }
                            brightnessDrag = nil
                            guard value != frame.brightness else { return }
                            Task { await model.update(frame.id, FramePatch(brightness: value)) { $0.brightness = value } }
                        }
                        .accessibilityLabel("Brightness")
                        Image(systemName: "sun.max.fill").foregroundStyle(Theme.secondary)
                    }
                }
                Divider().overlay(Theme.hairline)
                Toggle(isOn: Binding(get: { frame.easyToSee }, set: { on in
                    Task { await model.update(frame.id, FramePatch(easyToSee: on)) { $0.easyToSee = on } }
                })) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("Easy to see").foregroundStyle(Theme.ink)
                        Text("Bigger captions with more contrast, and bigger, simpler buttons on the frame. Timing and Cover or Whole stay here in the app.")
                            .font(.footnote)
                            .foregroundStyle(Theme.secondary)
                    }
                }
                .tint(Theme.accent)
                .sensoryFeedback(.selection, trigger: frame.easyToSee)
                Divider().overlay(Theme.hairline)
                Toggle(isOn: Binding(get: { frame.showCaptions }, set: { on in
                    Task { await model.update(frame.id, FramePatch(showCaptions: on)) { $0.showCaptions = on } }
                })) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("Show captions").foregroundStyle(Theme.ink)
                        Text("Add one from a photo's menu or the photo viewer.")
                            .font(.footnote)
                            .foregroundStyle(Theme.secondary)
                    }
                }
                .tint(Theme.accent)
                .sensoryFeedback(.selection, trigger: frame.showCaptions)
                Toggle(isOn: Binding(get: { frame.showLocation }, set: { on in
                    Task { await model.update(frame.id, FramePatch(showLocation: on)) { $0.showLocation = on } }
                })) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("Show location").foregroundStyle(Theme.ink)
                        Text("The place each photo was taken, when it's known.")
                            .font(.footnote)
                            .foregroundStyle(Theme.secondary)
                    }
                }
                .tint(Theme.accent)
                .sensoryFeedback(.selection, trigger: frame.showLocation)
                Divider().overlay(Theme.hairline)
                Toggle(isOn: Binding(get: { frame.guestUploads }, set: { on in
                    Task { await model.update(frame.id, FramePatch(guestUploads: on)) { $0.guestUploads = on } }
                })) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("Let visitors add photos").foregroundStyle(Theme.ink)
                        Text("Tapping the frame shows a code anyone there can scan to add a photo. It changes daily.")
                            .font(.footnote)
                            .foregroundStyle(Theme.secondary)
                    }
                }
                .tint(Theme.accent)
                .sensoryFeedback(.selection, trigger: frame.guestUploads)
                if frame.hiddenCount > 0 {
                    Divider().overlay(Theme.hairline)
                    HStack {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(frame.hiddenCount == 1 ? "1 photo hidden" : "\(frame.hiddenCount) photos hidden")
                                .foregroundStyle(Theme.ink)
                            Text("Someone hid them from this frame's screen.")
                                .font(.footnote)
                                .foregroundStyle(Theme.secondary)
                        }
                        Spacer()
                        Button("Show again") { Task { await model.unhidePhotos(frame.id) } }
                            .font(.subheadline.weight(.semibold))
                    }
                }
            }
            .card()
        }
    }

    /// One end of the night-off window, as a time picker that saves when it changes.
    private func nightTime(_ label: String, _ hhmm: String, _ frame: Frame, _ make: @escaping (String) -> NightOff) -> some View {
        DatePicker(label, selection: Binding(get: { NightOff.date(hhmm) }, set: { date in
            let value = make(NightOff.hhmm(date))
            guard value != frame.nightOff else { return }
            Task { await model.update(frame.id, FramePatch(nightOff: .some(value))) { $0.nightOff = value } }
        }), displayedComponents: .hourAndMinute)
        .foregroundStyle(Theme.ink)
        .tint(Theme.accent)
    }

    private var activity: some View {
        VStack(alignment: .leading, spacing: 10) {
            SectionHeading("Activity")
            VStack(spacing: 0) {
                if !eventsLoaded {
                    ForEach(0..<3, id: \.self) { _ in
                        RoundedRectangle(cornerRadius: 6).fill(Theme.fill).frame(height: 18).padding(.vertical, 13).shimmering()
                    }
                } else if events.isEmpty {
                    Text("Nothing yet. Touches, moves and naps show up here.")
                        .font(.subheadline)
                        .foregroundStyle(Theme.secondary)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.vertical, 12)
                }
                ForEach(Array(events.enumerated()), id: \.offset) { index, event in
                    HStack(spacing: 12) {
                        Image(systemName: Self.symbol(for: event))
                            .font(.body)
                            .foregroundStyle(Theme.accent)
                            .frame(width: 28)
                        Text(Self.describe(event)).foregroundStyle(Theme.ink)
                        Spacer()
                        Text(Format.whenShort(event.at)).foregroundStyle(Theme.secondary)
                    }
                    .font(.subheadline)
                    .frame(minHeight: 44)
                    .accessibilityElement(children: .combine)
                    if index < events.count - 1 { Divider().overlay(Theme.hairline).padding(.leading, 40) }
                }
            }
            .card(padding: 14)
        }
    }

    // MARK: Data

    private func saveName(_ frame: Frame) {
        let clean = newName.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !clean.isEmpty, clean != frame.name else { return }
        Task { await model.update(frame.id, FramePatch(name: clean)) { $0.name = clean } }
    }

    private func reload() async {
        async let frame: Void = model.refreshFrame(frameId)
        async let list = try? model.api.events(frameId: frameId, limit: 50)
        let (_, fetched) = await (frame, list)
        // "showing" happens every few minutes; the list is for people touching and moving frames.
        if let fetched {
            withAnimation(.smooth) {
                events = Array(fetched.filter { $0.kind != "showing" }.prefix(20))
                eventsLoaded = true
            }
        } else {
            eventsLoaded = true
        }
        if let frame = model.frame(frameId) { await model.loadPhotos(for: frame) }
    }

    static func describe(_ event: FrameEvent) -> String {
        switch event.kind {
        case "touched":
            switch event.detail {
            case "previous": return "Went back a photo"
            case "next": return "Skipped to the next photo"
            case "wake": return "Woken by a touch"
            default: return "Touched"
            }
        case "moved": return "Picked up or moved"
        case "turned": return event.detail == "portrait" ? "Turned to portrait" : "Turned to landscape"
        case "slept": return "Went to sleep"
        case "woke": return "Woke up"
        case "offline": return "Went offline"
        case "online": return "Came back online"
        case "claimed", "added": return "Added"
        default: return event.kind.prefix(1).uppercased() + event.kind.dropFirst()
        }
    }

    static func symbol(for event: FrameEvent) -> String {
        switch event.kind {
        case "touched": "hand.tap"
        case "moved": "arrow.up.and.down.and.arrow.left.and.right"
        case "turned": "rotate.right"
        case "slept": "moon.zzz"
        case "woke": "sun.max"
        case "offline": "wifi.slash"
        case "online": "wifi"
        case "claimed", "added": "plus.circle"
        default: "circle.dotted"
        }
    }
}

/// An album tile in the frame's album scroller: collage cover with a check badge when chosen.
private struct AlbumChoice: View {
    let album: Album
    let photos: [Photo]?
    let selected: Bool
    let toggle: () -> Void

    var body: some View {
        Button(action: toggle) {
            VStack(alignment: .leading, spacing: 6) {
                AlbumCollage(album: album, photos: photos, radius: 16)
                    .frame(width: 104, height: 104)
                    .overlay {
                        RoundedRectangle(cornerRadius: 16, style: .continuous)
                            .strokeBorder(selected ? Theme.accent : .clear, lineWidth: 3)
                    }
                    .overlay(alignment: .topTrailing) {
                        Image(systemName: selected ? "checkmark.circle.fill" : "circle")
                            .font(.title2)
                            .symbolRenderingMode(.palette)
                            .foregroundStyle(.white, selected ? Theme.accent : .black.opacity(0.25))
                            .contentTransition(.symbolEffect(.replace))
                            .padding(6)
                    }
                    .opacity(selected ? 1 : 0.8)
                Text(album.name)
                    .font(Theme.heading(.subheadline))
                    .foregroundStyle(Theme.ink)
                    .lineLimit(1)
                Text(Format.photos(album.photoCount))
                    .font(.caption)
                    .foregroundStyle(Theme.secondary)
                    .contentTransition(.numericText())
            }
            .frame(width: 104)
        }
        .buttonStyle(CardButtonStyle())
        .sensoryFeedback(.selection, trigger: selected)
        .animation(.snappy, value: selected)
        .accessibilityLabel("\(album.name), \(Format.photos(album.photoCount))")
        .accessibilityAddTraits(selected ? [.isSelected, .isButton] : .isButton)
    }
}

#if DEBUG
#Preview("Frame") {
    let model = AppModel.sample()
    return NavigationStack { FrameDetailView(frameId: "kitchen") }
        .environment(model)
        .environment(\.images, model.images)
        .tint(Theme.accent)
}
#endif
