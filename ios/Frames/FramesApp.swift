import BackgroundTasks
import SwiftUI
import UIKit
import UserNotifications

@main
struct FramesApp: App {
    @UIApplicationDelegateAdaptor(AppDelegate.self) private var delegate
    @Environment(\.scenePhase) private var scenePhase

    var body: some Scene {
        WindowGroup {
            RootView()
                .environment(delegate.model)
                .environment(\.images, delegate.model.images)
        }
        .onChange(of: scenePhase) { _, phase in
            if phase == .background { BackgroundSync.schedule() }
        }
        .backgroundTask(.appRefresh(BackgroundSync.identifier)) { [model = delegate.model] in
            BackgroundSync.schedule()
            await model.backgroundRefresh()
        }
    }
}

/// Background app refresh: iOS wakes Frames a few times a day to send new shared-album photos.
enum BackgroundSync {
    static let identifier = "com.nathancoleman.frames.sync"

    static func schedule() {
        let request = BGAppRefreshTaskRequest(identifier: identifier)
        request.earliestBeginDate = Date(timeIntervalSinceNow: 30 * 60)
        try? BGTaskScheduler.shared.submit(request)
    }
}

extension AppModel {
    func backgroundRefresh() async {
        guard isSignedIn else { return }
        await refreshAlbums()
        await syncSharedAlbums()
    }
}

final class AppDelegate: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate {
    @MainActor lazy var model = AppModel()

    func application(_ application: UIApplication,
                     didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil) -> Bool {
        UNUserNotificationCenter.current().delegate = self
        MainActor.assumeIsolated { Theme.applyNavigationBarFonts() }
        return true
    }

    func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken deviceToken: Data) {
        MainActor.assumeIsolated { model.push.didRegister(deviceToken) }
    }

    func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: Error) {
        MainActor.assumeIsolated { model.push.didFail() }
    }

    // Show "Kitchen was touched" even while the app is open.
    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification) async
        -> UNNotificationPresentationOptions {
        [.banner, .list, .sound]
    }

    // Tapping a notification about a frame opens that frame.
    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
        let frameId = response.notification.request.content.userInfo["frameId"] as? String
        await MainActor.run {
            if let frameId { model.open(frameId: frameId) }
        }
    }
}
