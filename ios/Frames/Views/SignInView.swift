import AuthenticationServices
import SwiftUI

struct SignInView: View {
    @Environment(AppModel.self) private var model
    @State private var isSigningIn = false
    @State private var error: String?
    @State private var errorCount = 0

    var body: some View {
        ZStack {
            SlowGallery()
                .ignoresSafeArea()
            LinearGradient(colors: [.black.opacity(0.05), .black.opacity(0.65)], startPoint: .top, endPoint: .bottom)
                .ignoresSafeArea()

            VStack(alignment: .leading, spacing: 0) {
                Spacer()
                VStack(alignment: .leading, spacing: 10) {
                    Text("Frames")
                        .font(Theme.heading(size: 56))
                    Text("Your photos, in the homes of the people you love.")
                        .font(.title3)
                        .foregroundStyle(.white.opacity(0.85))
                }
                .padding(.bottom, 40)

                VStack(spacing: 14) {
                    if let error {
                        Text(error)
                            .font(.subheadline.weight(.medium))
                            .multilineTextAlignment(.center)
                            .frame(maxWidth: .infinity)
                            .padding(12)
                            .glass(in: RoundedRectangle(cornerRadius: 14, style: .continuous))
                            .transition(.move(edge: .bottom).combined(with: .opacity))
                    }
                    SignInWithAppleButton(.signIn) { request in
                        request.requestedScopes = [.fullName, .email]
                    } onCompletion: { result in
                        Task { await handle(result) }
                    }
                    .signInWithAppleButtonStyle(.white)
                    .frame(height: 54)
                    .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
                    .disabled(isSigningIn)
                    .overlay {
                        if isSigningIn {
                            RoundedRectangle(cornerRadius: 14, style: .continuous)
                                .fill(.white)
                                .overlay(ProgressView().tint(.black))
                        }
                    }
                    #if DEBUG
                    if model.api.baseURL != ServerConfig.production {
                        Button("Sign in to the dev server") { Task { await devSignIn() } }
                            .font(.subheadline.weight(.semibold))
                            .frame(minHeight: 44)
                    }
                    #endif
                    Text("Only invited Apple accounts can sign in.")
                        .font(.footnote)
                        .foregroundStyle(.white.opacity(0.75))
                }
            }
            .foregroundStyle(.white)
            .padding(.horizontal, 28)
            .padding(.bottom, 24)
            .frame(maxWidth: 520)
        }
        .animation(.snappy, value: error)
        .sensoryFeedback(.error, trigger: errorCount)
        .preferredColorScheme(.dark)
    }

    private func fail(_ message: String) {
        error = message
        errorCount += 1
    }

    private func handle(_ result: Result<ASAuthorization, Error>) async {
        switch result {
        case .failure(let failure):
            if (failure as? ASAuthorizationError)?.code == .canceled { return }
            fail("Sign in with Apple didn't finish. Try again.")
        case .success(let auth):
            guard let credential = auth.credential as? ASAuthorizationAppleIDCredential,
                  let tokenData = credential.identityToken,
                  let token = String(data: tokenData, encoding: .utf8) else {
                fail("Sign in with Apple didn't finish. Try again.")
                return
            }
            let name = credential.fullName.map { PersonNameComponentsFormatter().string(from: $0) }.flatMap { $0.isEmpty ? nil : $0 }
            isSigningIn = true
            defer { isSigningIn = false }
            do {
                error = nil
                try await model.signIn(identityToken: token, name: name)
            } catch APIError.status(403, _) {
                fail("This Apple account isn't invited. Sign in with an invited Apple account.")
            } catch let failure {
                fail(AppModel.message(for: failure))
            }
        }
    }

    #if DEBUG
    private func devSignIn() async {
        isSigningIn = true
        defer { isSigningIn = false }
        do {
            try await model.devSignIn()
        } catch {
            fail(AppModel.message(for: error))
        }
    }
    #endif
}

/// A slow crossfade of soft photo-like gradients, each drifting and zooming a little.
private struct SlowGallery: View {
    private static let scenes: [[Color]] = [
        [Color(red: 0.96, green: 0.79, blue: 0.63), Color(red: 0.79, green: 0.54, blue: 0.37), Color(red: 0.43, green: 0.29, blue: 0.21)],
        [Color(red: 0.61, green: 0.76, blue: 0.79), Color(red: 0.31, green: 0.61, blue: 0.72), Color(red: 0.14, green: 0.29, blue: 0.37)],
        [Color(red: 0.85, green: 0.71, blue: 0.78), Color(red: 0.71, green: 0.44, blue: 0.52), Color(red: 0.36, green: 0.20, blue: 0.26)],
        [Color(red: 0.73, green: 0.80, blue: 0.64), Color(red: 0.56, green: 0.66, blue: 0.42), Color(red: 0.25, green: 0.33, blue: 0.19)],
    ]

    @State private var index = 0
    @State private var zoomed = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        ZStack {
            ForEach(Self.scenes.indices, id: \.self) { i in
                if i == index {
                    scene(Self.scenes[i])
                        .scaleEffect(zoomed ? 1.18 : 1.0, anchor: i.isMultiple(of: 2) ? .topLeading : .bottomTrailing)
                        .transition(.opacity)
                }
            }
        }
        .task {
            guard !reduceMotion else { return }
            while !Task.isCancelled {
                withAnimation(.linear(duration: 7)) { zoomed.toggle() }
                try? await Task.sleep(for: .seconds(6))
                withAnimation(.easeInOut(duration: 1.6)) { index = (index + 1) % Self.scenes.count }
            }
        }
        .accessibilityHidden(true)
    }

    private func scene(_ colors: [Color]) -> some View {
        GeometryReader { geo in
            ZStack {
                LinearGradient(colors: [colors[0], colors[1]], startPoint: .top, endPoint: .bottom)
                RadialGradient(colors: [.white.opacity(0.6), .clear], center: UnitPoint(x: 0.7, y: 0.25),
                               startRadius: 0, endRadius: geo.size.width * 0.5)
                Ellipse().fill(colors[1].opacity(0.9))
                    .frame(width: geo.size.width * 1.6, height: geo.size.height * 0.5)
                    .offset(x: -geo.size.width * 0.3, y: geo.size.height * 0.42)
                Ellipse().fill(colors[2])
                    .frame(width: geo.size.width * 1.8, height: geo.size.height * 0.5)
                    .offset(x: geo.size.width * 0.25, y: geo.size.height * 0.55)
            }
            .frame(width: geo.size.width, height: geo.size.height)
        }
    }
}

#if DEBUG
#Preview("Sign in") {
    SignInView().environment(AppModel.sample())
}
#endif
