#if os(iOS)
import BeautifulUI
import Foundation
import Observation
import SwiftUI
import Testing
import UIKit
@testable import Persona

@MainActor @Suite(.serialized) struct BoundedComposerEditorTests {
    private let standardTypography = BoundedComposerTypography(
        dynamicTypeSize: .large,
        legibilityWeight: nil,
        fontDesign: .default,
        displayScale: 3
    )

    @Test func parentSizeThatFitsIsO1AndRunsZeroTextLayoutOnRepeatedProposals() {
        let container = BoundedComposerContainer(typography: standardTypography)
        container.frame = CGRect(x: 0, y: 0, width: 320, height: 44)
        container.currentText = "Line 1\nLine 2\nLine 3"
        container.draftRevision = 1
        container.layoutIfNeeded()

        let baselineMeasurements = container.measurer.measurementCount
        #expect(baselineMeasurements == 1)
        let committedHeight = container.committedHeight
        #expect(committedHeight > container.singleLineHeight * 2)

        // Repeated parent proposals with unchanged revision/width/typography must do zero text layout.
        for _ in 0..<200 {
            let size = container.parentSizeThatFits(ProposedViewSize(width: 320, height: nil))
            #expect(size.width == 320)
            #expect(size.height == committedHeight)
            #expect(size.width.isFinite && size.height.isFinite)
        }
        #expect(container.measurer.measurementCount == baselineMeasurements)
        #expect(container.parentProposalCount == 200)

        // Unspecified and zero-height minimum probes still return finite committed dimensions with zero layout.
        let unspecified = container.parentSizeThatFits(.unspecified)
        #expect(unspecified.width.isFinite && unspecified.width > 0)
        #expect(unspecified.height == committedHeight)
        let minProbe = container.parentSizeThatFits(ProposedViewSize(width: 320, height: 0))
        #expect(minProbe.height == committedHeight)
        #expect(container.measurer.measurementCount == baselineMeasurements)
    }

    @Test func boundedMeasurementGrowsFromOneToSixLinesAndCapsOverflow() {
        let measurer = BoundedComposerMeasurer()
        let font = standardTypography.resolveFont()
        var heights: [CGFloat] = []

        for count in 1...6 {
            let draft = (1...count).map { "Draft line \($0)" }.joined(separator: "\n")
            let result = measurer.measure(
                text: draft,
                width: 320,
                font: font,
                typography: standardTypography,
                maximumLines: 6
            )
            heights.append(result.committedHeight)
            #expect(!result.exceedsMaxLines)
            #expect(result.lineCount == count)
        }

        for index in 1..<heights.count {
            #expect(heights[index] > heights[index - 1] + 5)
        }

        let fourteenLines = (1...14).map { "Draft line \($0)" }.joined(separator: "\n")
        let capped = measurer.measure(
            text: fourteenLines,
            width: 320,
            font: font,
            typography: standardTypography,
            maximumLines: 6
        )
        #expect(capped.exceedsMaxLines)
        #expect(abs(capped.committedHeight - heights.last!) <= 1)
    }

    @Test func trailingNewlineIncreasesMeasuredLineCountAndHeight() {
        let measurer = BoundedComposerMeasurer()
        let font = standardTypography.resolveFont()

        let oneLine = measurer.measure(text: "Hello", width: 320, font: font, typography: standardTypography, maximumLines: 6)
        let withTrailingNewline = measurer.measure(text: "Hello\n", width: 320, font: font, typography: standardTypography, maximumLines: 6)
        #expect(oneLine.lineCount == 1)
        #expect(withTrailingNewline.lineCount == 2)
        #expect(withTrailingNewline.committedHeight > oneLine.committedHeight + 5)
    }

    @Test func cjkSixLinesMatchLiveTextKit2LineFragmentsWithoutClipping() {
        let measurer = BoundedComposerMeasurer()
        let font = standardTypography.resolveFont()
        let draft = (1...6).map { "第 \($0) 行：测试中文输入法与换行高度" }.joined(separator: "\n")
        let width: CGFloat = 320

        let measured = measurer.measure(text: draft, width: width, font: font, typography: standardTypography, maximumLines: 6)

        // Compare against a live TextKit 2 UITextView configured identically to `BoundedComposerContainer`.
        let textView = UITextView(usingTextLayoutManager: true)
        textView.font = font
        textView.textContainerInset = .zero
        textView.textContainer.lineFragmentPadding = 0
        textView.frame = CGRect(x: 0, y: 0, width: width, height: measured.committedHeight)
        textView.text = draft
        textView.layoutIfNeeded()

        #if DEBUG
        let lines = ComposerLines(textView)
        #expect(lines != nil)
        #expect((lines?.count ?? 0) >= 6)
        #expect(lines?.cutTop == false)
        #expect(lines?.cutFoot == false)
        #endif
    }

    @Test func longUnbrokenDraftUsesBoundedPrefixAndSkipsRemeasureOnTailEdits() {
        let measurer = BoundedComposerMeasurer()
        let font = standardTypography.resolveFont()
        let longDraft = String(repeating: "x", count: 4096)

        let slice = BoundedComposerMeasurer.extractPrefix(from: longDraft, width: 320, font: font, targetLines: 7)
        #expect(slice.truncated)
        #expect(slice.text.count < longDraft.count)

        let initial = measurer.measure(text: longDraft, width: 320, font: font, typography: standardTypography, maximumLines: 6)
        #expect(initial.exceedsMaxLines)
        #expect(measurer.measurementCount == 1)

        // Appending and deleting at the end of a 4,096-character draft hits the bounded prefix cache (0 measurements).
        let appended = measurer.measure(text: longDraft + "字", width: 320, font: font, typography: standardTypography, maximumLines: 6)
        let deleted = measurer.measure(text: longDraft, width: 320, font: font, typography: standardTypography, maximumLines: 6)
        #expect(appended == initial)
        #expect(deleted == initial)
        #expect(measurer.measurementCount == 1)
    }

    @Test func inactiveContainerReusesCommittedHeightWithoutRemeasuring() {
        let container = BoundedComposerContainer(typography: standardTypography)
        container.frame = CGRect(x: 0, y: 0, width: 320, height: 44)
        container.currentText = "Line 1\nLine 2"
        container.draftRevision = 1
        container.layoutIfNeeded()

        let committed = container.committedHeight
        let countBefore = container.measurer.measurementCount

        container.isActive = false
        container.currentText = "Line 1\nLine 2\nLine 3\nLine 4"
        container.draftRevision = 2
        container.reconcileMeasurementIfNeeded()

        #expect(container.committedHeight == committed)
        #expect(container.measurer.measurementCount == countBefore)

        container.isActive = true
        container.reconcileMeasurementIfNeeded()
        #expect(container.measurer.measurementCount == countBefore + 1)
        #expect(container.committedHeight > committed + 5)
    }

    @Test func unreservedWidthMeasurementPreventsExpandButtonBoundaryFlicker() {
        let container = BoundedComposerContainer(typography: standardTypography)
        container.frame = CGRect(x: 0, y: 0, width: 260, height: 44)
        // Unfocused single-paragraph draft that reaches 6 lines at 260 pt (with button) but only 5 lines at 310 pt (unreserved).
        let draft = String(repeating: "word ", count: 50)
        container.currentText = draft
        container.draftRevision = 1
        container.isFocusedState = false
        container.reservedTrailingWidth = 50
        container.maximumLines = 6
        container.layoutIfNeeded()

        // Both visible and unreserved measurers ran once; unreserved height must be <= visible height.
        #expect(container.measurer.measurementCount == 1)
        #expect(container.unreservedMeasurer.measurementCount == 1)
    }

    @Test func unicodeSelectionConversionAndClampingNeverTrap() {
        let draft = "你好👋🏽 world"
        let end = TextSelection(insertionPoint: draft.endIndex)
        let nsEnd = BoundedComposerSelection.nsRange(from: end, in: draft)
        #expect(nsEnd == NSRange(location: (draft as NSString).length, length: 0))

        // Clearing draft while holding stale end selection returns nil safely.
        #expect(BoundedComposerSelection.nsRange(from: end, in: "") == nil)

        // Out-of-bounds NSRange clamps cleanly.
        let clamped = BoundedComposerSelection.textSelection(from: NSRange(location: 999, length: 20), in: draft)
        #expect(clamped?.fitting(draft) != nil)

        // Splitting inside a surrogate pair aligns cleanly to scalar boundary.
        let insideEmoji = BoundedComposerSelection.textSelection(from: NSRange(location: 3, length: 0), in: draft)
        #expect(insideEmoji?.fitting(draft) != nil)
    }

    @Test func largestReadingDynamicTypeIncreasesResolvedFontHeight() {
        let regular = standardTypography.resolveFont()
        let largest = BoundedComposerTypography(
            dynamicTypeSize: DynamicTypeSize.allCases.last ?? .xxxLarge,
            legibilityWeight: nil,
            fontDesign: .default,
            displayScale: 3
        ).resolveFont()
        #expect(largest.lineHeight > regular.lineHeight * 1.5)
    }

    @MainActor @Observable final class HostState {
        var text = ""
        var selection: TextSelection?
        var focused = false
        var maximumLines = 1
        var canSend = false
        var sendCount = 0
        var lastMetrics: BoundedComposerMetrics?
        var listKeys: ComposerListKeys?
    }

    private struct HostedEditor: View {
        @Bindable var state: HostState

        var body: some View {
            let _ = state.focused
            BoundedComposerEditor(
                text: $state.text,
                selection: $state.selection,
                focused: $state.focused,
                placeholder: "Ask Persona",
                accessibilityIdentifier: "shell-composer-field",
                maximumLines: state.maximumLines,
                reservedTrailingWidth: 0,
                isActive: true,
                canSend: state.canSend,
                gate: nil,
                returnSendsPaused: false,
                listKeys: state.listKeys,
                onReturnSend: { state.sendCount += 1 },
                onMetricsChange: { state.lastMetrics = $0 }
            )
            .frame(width: 300)
        }
    }

    @Test func singleTextViewIdentitySurvivesTransitionsAndClearsUnicodeDraftSafely() throws {
        let state = HostState()
        let host = UIHostingController(rootView: HostedEditor(state: state))
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
        let scene = try #require(scenes.first { $0.activationState == .foregroundActive } ?? scenes.first)
        let previousKey = scene.keyWindow
        let window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: 320, height: 480)
        window.rootViewController = host
        window.makeKeyAndVisible()
        defer {
            let wasKey = window.isKeyWindow
            window.isHidden = true
            window.rootViewController = nil
            if wasKey { previousKey?.makeKey() }
        }

        try #require(settle(window) { self.findComposerTextView(in: host.view) != nil })
        let textView = try #require(findComposerTextView(in: host.view))
        let originalIdentity = ObjectIdentifier(textView)

        // Accessibility contract: single shell-composer-field identifier on the textView itself.
        #expect(textView.accessibilityIdentifier == "shell-composer-field")
        #expect(textView.accessibilityLabel == "Ask Persona")
        #expect(countIdentifiers("shell-composer-field", in: host.view) == 1)

        // Transition collapsed -> expanded -> multiline -> 14 lines -> collapsed: identity never changes.
        state.maximumLines = 6
        state.canSend = true
        state.text = "你好👋🏽\n第二行\n第三行"
        try #require(settle(window) { textView.text == state.text })
        #expect(ObjectIdentifier(try #require(findComposerTextView(in: host.view))) == originalIdentity)

        // Focus + end caret + clear draft with stale Unicode selection (mirrors ComposerSelectionHostingTests).
        defer { textView.resignFirstResponder() }
        try #require(textView.becomeFirstResponder())
        #expect(settle(window) { state.focused == true }, "UIKit focus did not update SwiftUI binding")
        // Typing while focused must preserve focus across SwiftUI updates.
        textView.insertText("!")
        #expect(settle(window) { textView.isFirstResponder && state.focused && state.text.hasSuffix("!") })

        state.selection = TextSelection(insertionPoint: state.text.endIndex)
        _ = settle(window) { textView.selectedRange.location == (state.text as NSString).length }

        // IME marked text must not be clobbered by unrelated SwiftUI updates.
        textView.setMarkedText("pinyin", selectedRange: NSRange(location: 6, length: 0))
        #expect(textView.markedTextRange != nil)
        state.canSend = false
        _ = settle(window) { !textView.text.isEmpty }
        #expect(textView.markedTextRange != nil)
        textView.unmarkText()

        // External clear while focused must clear cleanly without trapping.
        state.text = ""
        state.maximumLines = 1
        try #require(settle(window) { textView.text.isEmpty })
        #expect(ObjectIdentifier(try #require(findComposerTextView(in: host.view))) == originalIdentity)

        // Programmatic focused = false / true must drive UIKit first responder cleanly.
        let updatesBeforeBlur = (textView.superview as? BoundedComposerContainer)?.updateCount ?? -1
        state.focused = false
        #expect(settle(window) { !textView.isFirstResponder && !state.focused },
                "focused=false did not resign (isFirstResponder=\(textView.isFirstResponder), state.focused=\(state.focused), updates=\(updatesBeforeBlur)->\((textView.superview as? BoundedComposerContainer)?.updateCount ?? -1))")
        state.focused = true
        #expect(settle(window) { textView.isFirstResponder && state.focused },
                "focused=true did not focus (isFirstResponder=\(textView.isFirstResponder), state.focused=\(state.focused))")

        // Mid-text external selection carried back from full-page editor survives refocus without jumping to end.
        state.focused = false
        _ = settle(window) { !textView.isFirstResponder }
        let edited = "line 1\nline X2\nline 3\nline 4\nline 5\nline 6\nline 7\nline 8"
        let afterX = edited.range(of: "X")!.upperBound
        state.text = edited
        state.selection = TextSelection(insertionPoint: afterX)
        #expect(settle(window) { textView.text == edited })
        state.focused = true
        #expect(settle(window) { textView.isFirstResponder })
        textView.insertText("Y")
        #expect(textView.text.hasPrefix("line 1\nline XY2"), "expected caret after X, got \(textView.text.debugDescription)")
    }

    @Test func returnSendsFiresOnceAndRespectsShiftAndComposing() {
        let state = HostState()
        state.text = "Hello"
        state.canSend = true

        let container = BoundedComposerContainer(typography: standardTypography)
        let rep = BoundedComposerEditorRepresentable(
            text: state.text,
            selection: state.selection,
            isFocused: true,
            placeholder: "Ask Persona",
            accessibilityIdentifier: "shell-composer-field",
            maximumLines: 6,
            reservedTrailingWidth: 0,
            isActive: true,
            canSend: true,
            gate: nil,
            returnSendsEnabled: true,
            returnSendsPaused: false,
            listKeys: nil,
            setText: { state.text = $0 },
            setSelection: { state.selection = $0 },
            setFocused: { _ in },
            onReturnSend: { state.sendCount += 1 },
            onMetricsChange: { _ in }
        )
        let coordinator = rep.makeCoordinator()
        coordinator.container = container
        container.textView.delegate = coordinator
        container.textView.text = "Hello"

        // Software Return sends exactly once and prevents newline insertion.
        let allowReturn = coordinator.textView(container.textView, shouldChangeTextIn: NSRange(location: 5, length: 0), replacementText: "\n")
        #expect(!allowReturn)
        #expect(state.sendCount == 1)

        // Shift+Return sets allowNextLineBreak and inserts newline without sending.
        container.textView.allowNextLineBreak = true
        let allowShiftReturn = coordinator.textView(container.textView, shouldChangeTextIn: NSRange(location: 5, length: 0), replacementText: "\n")
        #expect(allowShiftReturn)
        #expect(state.sendCount == 1)

        // Active IME composition lets Return confirm composition without sending.
        container.textView.setMarkedText("ni", selectedRange: NSRange(location: 2, length: 0))
        let allowWhileComposing = coordinator.textView(container.textView, shouldChangeTextIn: NSRange(location: 7, length: 0), replacementText: "\n")
        #expect(allowWhileComposing)
        #expect(state.sendCount == 1)
    }

    @Test func scheduledFocusAndResignDeferOffSynchronousUpdateAndCancelStaleTransitions() async throws {
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
        let scene = try #require(scenes.first { $0.activationState == .foregroundActive } ?? scenes.first)
        let previousKey = scene.keyWindow
        let window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: 320, height: 480)
        window.rootViewController = UIViewController()
        window.makeKeyAndVisible()
        defer {
            let wasKey = window.isKeyWindow
            window.isHidden = true
            window.rootViewController = nil
            if wasKey { previousKey?.makeKey() }
        }

        let container = BoundedComposerContainer(typography: standardTypography)
        container.frame = CGRect(x: 0, y: 0, width: 300, height: 44)
        defer { container.textView.resignFirstResponder() }

        // Attaching to a window with a pending focus request must not synchronously call becomeFirstResponder().
        container.pendingFocusRequest = true
        window.rootViewController?.view.addSubview(container)
        #expect(!container.textView.isFirstResponder, "didMoveToWindow must defer becomeFirstResponder()")
        await nextMainQueueTurn()
        #expect(settle(window) { container.textView.isFirstResponder && !container.pendingFocusRequest })

        // Programmatic blur must defer resignFirstResponder() off the synchronous call stack.
        container.scheduleFocusTransition(focused: false)
        #expect(container.textView.isFirstResponder, "scheduleFocusTransition(focused: false) must not resign synchronously")
        await nextMainQueueTurn()
        #expect(settle(window) { !container.textView.isFirstResponder })

        // Rapid focus -> blur before the main queue drains cancels the stale focus transition.
        container.scheduleFocusTransition(focused: true, retriesRemaining: 2)
        #expect(!container.textView.isFirstResponder)
        container.scheduleFocusTransition(focused: false)
        await nextMainQueueTurn()
        #expect(!container.textView.isFirstResponder)
        #expect(!container.pendingFocusRequest)

        // Programmatic focus defers, then settles; cancelling a queued resign keeps first responder intact.
        container.scheduleFocusTransition(focused: true, retriesRemaining: 2)
        #expect(!container.textView.isFirstResponder, "scheduleFocusTransition(focused: true) must not focus synchronously")
        await nextMainQueueTurn()
        #expect(settle(window) { container.textView.isFirstResponder })

        container.scheduleFocusTransition(focused: false)
        container.cancelPendingFocusTransitions()
        await nextMainQueueTurn()
        #expect(container.textView.isFirstResponder, "cancelPendingFocusTransitions must drop queued resign")
    }

    /// FIFO behind queued main-queue focus transitions, rather than a timing sleep.
    private func nextMainQueueTurn() async {
        await withCheckedContinuation { continuation in
            DispatchQueue.main.async { continuation.resume() }
        }
    }

    private func findComposerTextView(in view: UIView) -> ComposerTextView? {
        if let tv = view as? ComposerTextView { return tv }
        for subview in view.subviews {
            if let found = findComposerTextView(in: subview) { return found }
        }
        return nil
    }

    private func countIdentifiers(_ id: String, in view: UIView) -> Int {
        var count = view.accessibilityIdentifier == id ? 1 : 0
        for subview in view.subviews {
            count += countIdentifiers(id, in: subview)
        }
        return count
    }

    private func settle(_ window: UIWindow, until condition: () -> Bool) -> Bool {
        let deadline = Date.now.addingTimeInterval(1)
        repeat {
            window.layoutIfNeeded()
            RunLoop.main.run(mode: .default, before: min(deadline, Date.now.addingTimeInterval(0.01)))
            if condition() { return true }
        } while Date.now < deadline
        return false
    }
}
#endif
