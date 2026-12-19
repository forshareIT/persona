#if os(iOS)
import BeautifulUI
import GameController
import SwiftUI
import UIKit

/// Quantized metrics published by `BoundedComposerEditor` outside parent sizing.
struct BoundedComposerMetrics: Equatable {
    /// Committed visible height of the editor, capped at `maximumLines`.
    var committedHeight: CGFloat
    /// Bounded draft height measured at the unreserved width (up to `maximumLines + 1` lines),
    /// consumed by `ComposerGrowth.showsExpandButton`.
    var textHeight: CGFloat
    /// Single-line height for the current reading typography.
    var lineHeight: CGFloat
    /// Whether the draft exceeds `maximumLines` at the committed width.
    var exceedsMaxLines: Bool
}

/// Bounded native iOS composer editor leaf hosting a single `UITextView` inside a fixed-contract container.
///
/// Architectural contract (#32103):
/// - Parent sizing (`sizeThatFits`) is strictly O(1): returns finite committed dimensions without scheduling
///   full-document layout, without calling free-height `UITextView.sizeThatFits`, without calling `ensureLayout`
///   over the whole document, without calling `layoutIfNeeded()`, and without mutating SwiftUI state synchronously.
/// - Internal bounded TextKit 2 measurement runs only when the draft revision, pixel-aligned width, typography,
///   or line limit changes, and stops at `maximumLines + 1` lines on a bounded prefix so multi-thousand-character
///   drafts never force full-document layout.
/// - Preserves one `UITextView` editing identity across collapsed/expanded transitions, 1–6 line growth,
///   attachments, quotes, and toolbar updates, while keeping IME marked text, Unicode selection, Return Key Sends,
///   physical keyboard `@` menu navigation, AX5 reading typography, and a single accessibility identifier intact.
struct BoundedComposerEditor: View {
    @Binding var text: String
    @Binding var selection: TextSelection?
    @Binding var focused: Bool
    var placeholder: String
    var accessibilityIdentifier: String
    var maximumLines: Int
    var reservedTrailingWidth: CGFloat
    var isActive: Bool
    var canSend: Bool
    var gate: (() -> Void)?
    var returnSendsPaused: Bool
    var listKeys: ComposerListKeys?
    var onReturnSend: () -> Void
    var onMetricsChange: (BoundedComposerMetrics) -> Void

    @StoredValue(ReturnSends.enabledKey) private var returnSendsEnabled = false

    var body: some View {
        BoundedComposerEditorRepresentable(
            text: text,
            selection: selection,
            isFocused: focused,
            placeholder: placeholder,
            accessibilityIdentifier: accessibilityIdentifier,
            maximumLines: max(1, maximumLines),
            reservedTrailingWidth: max(0, reservedTrailingWidth),
            isActive: isActive,
            canSend: canSend,
            gate: gate,
            returnSendsEnabled: returnSendsEnabled,
            returnSendsPaused: returnSendsPaused,
            listKeys: listKeys,
            setText: { text = $0 },
            setSelection: { selection = $0 },
            setFocused: { focused = $0 },
            onReturnSend: onReturnSend,
            onMetricsChange: onMetricsChange
        )
    }
}

/// Captures the typography inputs that affect line wrapping and heights.
struct BoundedComposerTypography: Equatable {
    var dynamicTypeSize: DynamicTypeSize
    var legibilityWeight: LegibilityWeight?
    var fontDesign: Font.Design
    var displayScale: CGFloat

    var contentSizeCategory: UIContentSizeCategory {
        UIContentSizeCategory(dynamicTypeSize)
    }

    var effectiveScale: CGFloat {
        displayScale > 0 ? displayScale : 2
    }

    func resolveFont() -> UIFont {
        let traits = UITraitCollection { mutable in
            mutable.preferredContentSizeCategory = contentSizeCategory
            mutable.legibilityWeight = legibilityWeight == .bold ? .bold : .regular
        }
        var descriptor = UIFontDescriptor.preferredFontDescriptor(withTextStyle: .body, compatibleWith: traits)
        if let systemDesign = Self.systemDesign(for: fontDesign),
           let designed = descriptor.withDesign(systemDesign) {
            descriptor = designed
        }
        return UIFont(descriptor: descriptor, size: 0)
    }

    private static func systemDesign(for design: Font.Design) -> UIFontDescriptor.SystemDesign? {
        switch design {
        case .default: return nil
        case .rounded: return .rounded
        case .serif: return .serif
        case .monospaced: return .monospaced
        @unknown default: return nil
        }
    }
}

/// Pixel-quantization helpers shared by sizing, measurement, and width commitment.
nonisolated enum BoundedComposerQuantize {
    static func ceilToPixel(_ value: CGFloat, scale: CGFloat) -> CGFloat {
        guard value.isFinite, value > 0 else { return 0 }
        let s = scale > 0 ? scale : 2
        return ceil(value * s) / s
    }

    static func floorToPixel(_ value: CGFloat, scale: CGFloat) -> CGFloat {
        guard value.isFinite, value > 0 else { return 0 }
        let s = scale > 0 ? scale : 2
        return floor(value * s) / s
    }
}

/// Safe `NSRange` <-> SwiftUI `TextSelection` conversions that clamp Unicode/surrogate boundaries
/// and never trap on stale indices after clearing a draft (#26842).
nonisolated enum BoundedComposerSelection {
    static func nsRange(from selection: TextSelection?, in text: String) -> NSRange? {
        guard let fitted = selection?.fitting(text) else { return nil }
        switch fitted.indices {
        case .selection(let range):
            return clamp(NSRange(range, in: text), utf16Length: text.utf16.count)
        case .multiSelection(let ranges):
            guard let first = ranges.ranges.first else { return nil }
            return clamp(NSRange(first, in: text), utf16Length: text.utf16.count)
        @unknown default:
            return nil
        }
    }

    static func textSelection(from nsRange: NSRange, in text: String) -> TextSelection? {
        guard nsRange.location != NSNotFound else { return nil }
        let clamped = clamp(nsRange, utf16Length: text.utf16.count)
        if let range = Range(clamped, in: text) {
            let candidate = TextSelection(range: range)
            if candidate.fitting(text) != nil {
                return candidate
            }
        }
        let lower = scalarAlignedIndex(utf16Offset: clamped.location, in: text)
        let upper = scalarAlignedIndex(utf16Offset: clamped.location + clamped.length, in: text)
        return TextSelection(range: lower..<max(lower, upper))
    }

    static func clamp(_ range: NSRange, utf16Length: Int) -> NSRange {
        let len = max(0, utf16Length)
        let loc = min(max(0, range.location), len)
        let span = min(max(0, range.length), len - loc)
        return NSRange(location: loc, length: span)
    }

    private static func scalarAlignedIndex(utf16Offset: Int, in text: String) -> String.Index {
        let clamped = min(max(0, utf16Offset), text.utf16.count)
        var offset = clamped
        while offset > 0 {
            let candidate = String.Index(utf16Offset: offset, in: text)
            if String.Index(candidate, within: text.unicodeScalars) != nil {
                return candidate
            }
            offset -= 1
        }
        return text.startIndex
    }
}

/// Bounded TextKit 2 measurer that caps work to `maximumLines + 1` visual lines on a bounded prefix.
///
/// Uses a reusable scratch `NSTextContentStorage` / `NSTextLayoutManager` / `NSTextContainer` so it
/// matches `UITextView`'s TextKit 2 font fallback (CJK, Emoji, fullwidth punctuation) without touching
/// the live `UITextView` or triggering full-document layout on multi-thousand-character drafts.
@MainActor final class BoundedComposerMeasurer {
    struct PrefixSlice: Equatable {
        let text: String
        let truncated: Bool
    }

    private struct CacheKey: Equatable {
        let slice: PrefixSlice
        let width: CGFloat
        let typography: BoundedComposerTypography
        let maximumLines: Int
    }

    struct Result: Equatable {
        let committedHeight: CGFloat
        let textHeight: CGFloat
        let lineHeight: CGFloat
        let lineCount: Int
        let exceedsMaxLines: Bool
    }

    private lazy var textStorage = NSTextContentStorage()
    private lazy var layoutManager: NSTextLayoutManager = {
        let manager = NSTextLayoutManager()
        textStorage.addTextLayoutManager(manager)
        manager.textContainer = textContainer
        return manager
    }()
    private lazy var textContainer: NSTextContainer = {
        let container = NSTextContainer(size: CGSize(width: 0, height: 0))
        container.lineFragmentPadding = 0
        container.maximumNumberOfLines = 0
        return container
    }()

    private var lastKey: CacheKey?
    private var lastResult: Result?

    /// Number of actual TextKit 2 measurement passes executed (exposed for unit tests).
    private(set) var measurementCount = 0

    /// Extracts a bounded prefix guaranteed to fill at least `targetLines` visual lines.
    static func extractPrefix(from text: String, width: CGFloat, font: UIFont, targetLines: Int) -> PrefixSlice {
        let lines = max(1, targetLines)
        // Conservative lower bound on average narrow glyph width so even narrow Latin ("iii...") fills targetLines.
        let minCharWidth = max(2.0, font.pointSize * 0.18)
        let charsPerLine = max(16, Int(ceil(width / minCharWidth)))
        let maxUTF16 = max(256, charsPerLine * (lines + 1))

        var newlines = 0
        var utf16Count = 0
        var index = text.startIndex
        while index < text.endIndex {
            let ch = text[index]
            let next = text.index(after: index)
            utf16Count += ch.utf16.count
            if ch == "\n" || ch == "\r" || ch == "\r\n" {
                newlines += 1
                if newlines >= lines {
                    return PrefixSlice(text: String(text[..<next]), truncated: next < text.endIndex)
                }
            }
            if utf16Count >= maxUTF16 {
                return PrefixSlice(text: String(text[..<next]), truncated: next < text.endIndex)
            }
            index = next
        }
        return PrefixSlice(text: text, truncated: false)
    }

    func measure(text: String, width: CGFloat, font: UIFont, typography: BoundedComposerTypography, maximumLines: Int) -> Result {
        let scale = typography.effectiveScale
        let quantizedWidth = BoundedComposerQuantize.floorToPixel(width, scale: scale)
        let singleLine = BoundedComposerQuantize.ceilToPixel(font.lineHeight, scale: scale)
        let clampedMaxLines = max(1, maximumLines)

        guard !text.isEmpty, quantizedWidth > 0 else {
            return Result(
                committedHeight: singleLine,
                textHeight: singleLine,
                lineHeight: singleLine,
                lineCount: 1,
                exceedsMaxLines: false
            )
        }

        let targetLines = clampedMaxLines + 1
        let slice = Self.extractPrefix(from: text, width: quantizedWidth, font: font, targetLines: targetLines)
        let key = CacheKey(slice: slice, width: quantizedWidth, typography: typography, maximumLines: clampedMaxLines)
        if key == lastKey, let cached = lastResult {
            return cached
        }

        #if DEBUG || PERF_SIGNPOST
        ChatBaseline.count("textMeasurement")
        #endif
        measurementCount += 1

        // Append a space after an untruncated trailing newline so TextKit 2 always emits the new empty line fragment.
        let sample: String
        if !slice.truncated && (slice.text.hasSuffix("\n") || slice.text.hasSuffix("\r")) {
            sample = slice.text + " "
        } else {
            sample = slice.text
        }

        let manager = layoutManager
        textContainer.size = CGSize(width: quantizedWidth, height: 0)
        textStorage.attributedString = NSAttributedString(string: sample, attributes: [.font: font])

        var lineCount = 0
        var heightAtMaxLines: CGFloat = 0
        var heightAtTargetLines: CGFloat = 0
        var firstLineHeight = singleLine

        if let start = manager.textContentManager?.documentRange.location {
            manager.enumerateTextLayoutFragments(from: start, options: [.ensuresLayout]) { fragment in
                let originY = fragment.layoutFragmentFrame.minY
                for line in fragment.textLineFragments {
                    lineCount += 1
                    let bottom = originY + line.typographicBounds.maxY
                    if lineCount == 1 {
                        firstLineHeight = max(singleLine, line.typographicBounds.height)
                    }
                    if lineCount <= clampedMaxLines {
                        heightAtMaxLines = max(heightAtMaxLines, bottom)
                    }
                    if lineCount <= targetLines {
                        heightAtTargetLines = max(heightAtTargetLines, bottom)
                    }
                    if lineCount >= targetLines {
                        return false
                    }
                }
                return true
            }
        }

        let finalCommitted = BoundedComposerQuantize.ceilToPixel(max(singleLine, heightAtMaxLines), scale: scale)
        let finalTextHeight = BoundedComposerQuantize.ceilToPixel(max(finalCommitted, heightAtTargetLines), scale: scale)
        let finalLineHeight = BoundedComposerQuantize.ceilToPixel(firstLineHeight, scale: scale)
        let exceeds = lineCount > clampedMaxLines || slice.truncated

        let result = Result(
            committedHeight: finalCommitted,
            textHeight: finalTextHeight,
            lineHeight: finalLineHeight,
            lineCount: max(1, lineCount),
            exceedsMaxLines: exceeds
        )
        lastKey = key
        lastResult = result
        return result
    }
}

/// Native `UITextView` subclass that preserves a single TextKit 2 identity, intercepts hardware keys
/// for `@` mention menus and Return Key Sends cleanly, and never runs full-document layout for parents.
final class ComposerTextView: UITextView {
    var listKeys: ComposerListKeys?
    var returnSendsEnabled = false
    var returnSendsPaused = false
    var onReturnSend: (() -> Void)?
    /// Set when a hardware Shift+Return or Option+Return is pressed so `shouldChangeTextIn` keeps the newline.
    var allowNextLineBreak = false

    override func pressesBegan(_ presses: Set<UIPress>, with event: UIPressesEvent?) {
        var remaining = Set<UIPress>()
        let composing = TypedText.composing(self)

        for press in presses {
            guard let key = press.key else {
                remaining.insert(press)
                continue
            }
            let modifiers = key.modifierFlags.subtracting([.alphaShift, .numericPad])

            // Physical keyboard navigation for open composer suggestion lists (`@` mention and `/` slash).
            if let listKeys, !composing, modifiers.isEmpty {
                let handled: Bool
                switch key.keyCode {
                case .keyboardUpArrow:
                    handled = listKeys.press(.up)
                case .keyboardDownArrow:
                    handled = listKeys.press(.down)
                case .keyboardReturnOrEnter, .keypadEnter, .keyboardTab:
                    handled = listKeys.press(.pick)
                case .keyboardEscape:
                    handled = listKeys.handleEscape()
                default:
                    handled = false
                }
                if handled { continue }
            }

            // Hardware Return Key Sends: plain Return sends once; Shift/Option+Return inserts a newline; ⌘⏎ stays shortcut.
            if returnSendsEnabled, !returnSendsPaused,
               key.keyCode == .keyboardReturnOrEnter || key.keyCode == .keypadEnter {
                if modifiers.contains(.shift) || modifiers.contains(.alternate) {
                    allowNextLineBreak = true
                    remaining.insert(press)
                    continue
                }
                if modifiers.isEmpty, !composing {
                    onReturnSend?()
                    continue
                }
            }

            remaining.insert(press)
        }

        if !remaining.isEmpty {
            super.pressesBegan(remaining, with: event)
        }
    }

    static var hardwareLineBreakKeyHeld: Bool {
        guard let keys = GCKeyboard.coalesced?.keyboardInput else { return false }
        return ReturnSends.lineBreakKeyHeld { keys.button(forKeyCode: $0)?.isPressed == true }
    }
}

/// Fixed-contract UIKit container hosting a single `ComposerTextView`.
///
/// Owns committed pixel-aligned width, committed height, and bounded measurement so SwiftUI parent
/// `sizeThatFits` proposals remain strictly O(1) with zero text layout.
@MainActor final class BoundedComposerContainer: UIView {
    let textView: ComposerTextView
    let measurer = BoundedComposerMeasurer()
    let unreservedMeasurer = BoundedComposerMeasurer()

    private(set) var committedWidth: CGFloat = 0
    private(set) var committedHeight: CGFloat
    private(set) var singleLineHeight: CGFloat
    private(set) var currentTypography: BoundedComposerTypography
    private(set) var currentFont: UIFont

    var draftRevision: UInt64 = 0
    var currentText: String = ""
    var maximumLines: Int = ComposerGrowth.maximumLines
    var reservedTrailingWidth: CGFloat = 0
    var isActive: Bool = true
    var isFocusedState: Bool = false
    var pendingFocusRequest: Bool = false
    /// Selection applied from SwiftUI while unfocused (e.g. returning from full-page editor), restored on first responder.
    var pendingExternalSelection: NSRange?
    /// True while restoring `pendingExternalSelection` across `becomeFirstResponder()`, preventing transient caret echoes.
    var isRestoringFocusSelection: Bool = false
    private var pendingResignRequest: Bool = false
    private var focusTransitionScheduled: Bool = false
    private var focusTransitionGeneration: UInt64 = 0

    var onMetricsPublish: ((BoundedComposerMetrics) -> Void)?

    private struct MeasurementInput: Equatable {
        let revision: UInt64
        let width: CGFloat
        let reservedTrailingWidth: CGFloat
        let typography: BoundedComposerTypography
        let maximumLines: Int
    }

    private var lastMeasuredInput: MeasurementInput?
    private var lastPublishedMetrics: BoundedComposerMetrics?
    private var pendingMetrics: BoundedComposerMetrics?
    private var pendingInvalidateSize = false
    private var publishScheduled = false

    /// Number of O(1) parent `sizeThatFits` calls served (for diagnostics/tests).
    private(set) var parentProposalCount = 0
    /// Number of `updateUIView` calls applied (for diagnostics/tests).
    var updateCount = 0

    init(typography: BoundedComposerTypography) {
        self.currentTypography = typography
        let font = typography.resolveFont()
        self.currentFont = font
        let lineHeight = BoundedComposerQuantize.ceilToPixel(font.lineHeight, scale: typography.effectiveScale)
        self.singleLineHeight = lineHeight
        self.committedHeight = lineHeight
        self.textView = ComposerTextView(usingTextLayoutManager: true)
        super.init(frame: .zero)

        backgroundColor = .clear
        isAccessibilityElement = false

        textView.backgroundColor = .clear
        textView.font = font
        textView.adjustsFontForContentSizeCategory = false
        textView.textContainerInset = .zero
        textView.textContainer.lineFragmentPadding = 0
        textView.isScrollEnabled = true
        textView.showsHorizontalScrollIndicator = false
        textView.showsVerticalScrollIndicator = false
        textView.alwaysBounceVertical = false
        textView.alwaysBounceHorizontal = false
        textView.contentInsetAdjustmentBehavior = .never
        textView.automaticallyAdjustsScrollIndicatorInsets = false
        textView.dataDetectorTypes = []
        textView.keyboardDismissMode = .none
        textView.clipsToBounds = true
        textView.enablesReturnKeyAutomatically = false
        textView.setContentHuggingPriority(.defaultLow, for: .horizontal)
        textView.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        textView.setContentHuggingPriority(.required, for: .vertical)
        textView.setContentCompressionResistancePriority(.required, for: .vertical)

        addSubview(textView)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError("init(coder:) has not been implemented") }

    override var intrinsicContentSize: CGSize {
        CGSize(width: UIView.noIntrinsicMetric, height: committedHeight)
    }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        if window != nil {
            if pendingFocusRequest {
                scheduleFocusTransition(focused: true, retriesRemaining: 12)
            }
            reconcileMeasurementIfNeeded()
        }
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let previousHeight = textView.frame.height
        if textView.frame != bounds {
            textView.frame = bounds
        }

        let scale = currentTypography.effectiveScale
        let quantizedWidth = BoundedComposerQuantize.floorToPixel(bounds.width, scale: scale)
        if quantizedWidth > 0, quantizedWidth != committedWidth {
            committedWidth = quantizedWidth
            #if DEBUG || PERF_SIGNPOST
            ChatBaseline.count("committedWidth")
            #endif
        }

        reconcileMeasurementIfNeeded()

        // After the box grows taller, keep the focused field from remaining scrolled past the content end (#909).
        if isActive, textView.isFirstResponder, abs(bounds.height - previousHeight) > 0.5 {
            TextViewScroll.settle(textView)
        }
    }

    /// Strictly O(1) parent sizing: never touches TextKit, `UITextView.sizeThatFits`, `ensureLayout`,
    /// `layoutIfNeeded`, or SwiftUI `@State`.
    func parentSizeThatFits(_ proposal: ProposedViewSize) -> CGSize {
        parentProposalCount += 1
        let width: CGFloat
        if let proposedWidth = proposal.width, proposedWidth.isFinite, proposedWidth >= 0 {
            width = proposedWidth
        } else if committedWidth > 0 {
            width = committedWidth
        } else {
            width = Theme.Size.tapTarget * 3
        }

        let height: CGFloat
        if let proposedHeight = proposal.height, proposedHeight.isFinite, proposedHeight > 0 {
            height = min(committedHeight, max(singleLineHeight, proposedHeight))
        } else {
            height = committedHeight
        }
        return CGSize(width: width, height: height)
    }

    func updateTypographyIfNeeded(_ typography: BoundedComposerTypography) {
        let category = typography.contentSizeCategory
        if !traitOverrides.contains(UITraitPreferredContentSizeCategory.self)
            || traitOverrides.preferredContentSizeCategory != category {
            traitOverrides.preferredContentSizeCategory = category
        }
        guard typography != currentTypography else { return }
        currentTypography = typography
        let font = typography.resolveFont()
        currentFont = font
        textView.font = font
        let lineHeight = BoundedComposerQuantize.ceilToPixel(font.lineHeight, scale: typography.effectiveScale)
        singleLineHeight = lineHeight
        if currentText.isEmpty && committedHeight != lineHeight {
            committedHeight = lineHeight
        }
    }

    func cancelPendingFocusTransitions() {
        focusTransitionGeneration &+= 1
        pendingFocusRequest = false
        pendingResignRequest = false
        focusTransitionScheduled = false
    }

    /// Schedules UIKit first-responder changes outside SwiftUI's `updateUIView` / `didMoveToWindow`
    /// AttributeGraph update pass. Calling `becomeFirstResponder()` or `resignFirstResponder()`
    /// synchronously inside `AG::Graph::UpdateStack::update()` re-enters SwiftUI's responder bridge
    /// (`AGGraphGetWeakValue`) and can deadlock in an AttributeGraph cycle (`AG::Graph::print_cycle`).
    func scheduleFocusTransition(focused: Bool, retriesRemaining: Int = 12) {
        if focused {
            if pendingFocusRequest && focusTransitionScheduled && !pendingResignRequest {
                return
            }
            focusTransitionGeneration &+= 1
            let generation = focusTransitionGeneration
            pendingFocusRequest = true
            pendingResignRequest = false
            focusTransitionScheduled = true
            DispatchQueue.main.async { [weak self] in
                guard let self, self.focusTransitionGeneration == generation else { return }
                self.focusTransitionScheduled = false
                self.fulfillPendingFocusIfNeeded(retriesRemaining: retriesRemaining, generation: generation)
            }
        } else {
            if pendingResignRequest && focusTransitionScheduled && !pendingFocusRequest {
                return
            }
            focusTransitionGeneration &+= 1
            let generation = focusTransitionGeneration
            pendingFocusRequest = false
            guard textView.isFirstResponder else {
                pendingResignRequest = false
                focusTransitionScheduled = false
                return
            }
            pendingResignRequest = true
            focusTransitionScheduled = true
            DispatchQueue.main.async { [weak self] in
                guard let self, self.focusTransitionGeneration == generation else { return }
                self.focusTransitionScheduled = false
                guard self.pendingResignRequest else { return }
                self.pendingResignRequest = false
                if self.textView.isFirstResponder {
                    self.textView.resignFirstResponder()
                }
            }
        }
    }

    func fulfillPendingFocusIfNeeded(retriesRemaining: Int = 0, generation: UInt64? = nil) {
        if let generation, generation != focusTransitionGeneration {
            return
        }
        guard pendingFocusRequest, window != nil, textView.isEditable, !textView.isFirstResponder else {
            if textView.isFirstResponder { pendingFocusRequest = false }
            return
        }
        let activeGeneration = generation ?? focusTransitionGeneration
        let restoringRange = pendingExternalSelection
        isRestoringFocusSelection = restoringRange != nil
        defer { isRestoringFocusSelection = false }
        let ok = textView.becomeFirstResponder()
        if ok {
            pendingFocusRequest = false
            if let range = pendingExternalSelection {
                pendingExternalSelection = nil
                let clamped = BoundedComposerSelection.clamp(range, utf16Length: (textView.text as NSString?)?.length ?? 0)
                if textView.selectedRange != clamped {
                    textView.selectedRange = clamped
                }
                let expectedRevision = draftRevision
                // Re-apply once on the next runloop turn if UIKit's TextKit 2 focus acquisition moved the caret.
                RunLoop.main.perform { [weak self] in
                    guard let self, self.draftRevision == expectedRevision, self.textView.isFirstResponder else { return }
                    let target = BoundedComposerSelection.clamp(clamped, utf16Length: (self.textView.text as NSString?)?.length ?? 0)
                    if self.textView.selectedRange != target {
                        self.isRestoringFocusSelection = true
                        self.textView.selectedRange = target
                        self.isRestoringFocusSelection = false
                    }
                }
            }
        } else if retriesRemaining > 0 {
            // A dismissing modal sheet (e.g. ComposerPageEditor) may temporarily reject first responder for a few frames.
            DispatchQueue.main.asyncAfter(deadline: .now() + .milliseconds(50)) { [weak self] in
                self?.fulfillPendingFocusIfNeeded(retriesRemaining: retriesRemaining - 1, generation: activeGeneration)
            }
        }
    }

    var isSceneActive: Bool {
        guard let scene = window?.windowScene else { return true }
        return scene.activationState != .background && scene.activationState != .foregroundInactive
    }

    /// Runs bounded measurement only when active and a sizing input actually changed.
    func reconcileMeasurementIfNeeded() {
        guard isActive, isSceneActive else { return }
        let width = committedWidth
        guard width > 0 else { return }

        let quantizedReserved = BoundedComposerQuantize.floorToPixel(reservedTrailingWidth, scale: currentTypography.effectiveScale)
        // Unreserved width only affects `ComposerGrowth.showsExpandButton` for single-paragraph drafts that reach the
        // expand threshold at the narrower reserved width; keeping it current avoids both redundant passes on short
        // drafts and a 1-frame expand-button flicker when blurring a boundary-length draft (#32104).
        let couldNeedUnreserved = quantizedReserved > 0 && !currentText.isEmpty && !currentText.contains("\n")

        let input = MeasurementInput(
            revision: draftRevision,
            width: width,
            reservedTrailingWidth: couldNeedUnreserved ? quantizedReserved : 0,
            typography: currentTypography,
            maximumLines: maximumLines
        )
        guard input != lastMeasuredInput else { return }
        lastMeasuredInput = input

        let visible = measurer.measure(
            text: currentText,
            width: width,
            font: currentFont,
            typography: currentTypography,
            maximumLines: maximumLines
        )

        let expandTextHeight: CGFloat
        if couldNeedUnreserved,
           ComposerGrowth.offersExpansion(textHeight: visible.textHeight, lineHeight: visible.lineHeight, maximumLines: maximumLines) {
            let unreserved = unreservedMeasurer.measure(
                text: currentText,
                width: width + quantizedReserved,
                font: currentFont,
                typography: currentTypography,
                maximumLines: maximumLines
            )
            expandTextHeight = unreserved.textHeight
        } else {
            expandTextHeight = visible.textHeight
        }

        let metrics = BoundedComposerMetrics(
            committedHeight: visible.committedHeight,
            textHeight: expandTextHeight,
            lineHeight: visible.lineHeight,
            exceedsMaxLines: visible.exceedsMaxLines
        )

        let heightChanged = abs(committedHeight - metrics.committedHeight) > 0.25
        if heightChanged {
            committedHeight = metrics.committedHeight
        }
        if textView.showsVerticalScrollIndicator != metrics.exceedsMaxLines {
            textView.showsVerticalScrollIndicator = metrics.exceedsMaxLines
        }

        guard metrics != lastPublishedMetrics else { return }
        lastPublishedMetrics = metrics
        #if DEBUG || PERF_SIGNPOST
        ChatBaseline.count("heightPublication")
        #endif
        scheduleMetricsPublish(metrics, invalidateSize: heightChanged)
    }

    private func scheduleMetricsPublish(_ metrics: BoundedComposerMetrics, invalidateSize: Bool) {
        pendingMetrics = metrics
        pendingInvalidateSize = pendingInvalidateSize || invalidateSize
        guard !publishScheduled else { return }
        publishScheduled = true
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.publishScheduled = false
            let shouldInvalidate = self.pendingInvalidateSize
            self.pendingInvalidateSize = false
            guard let latest = self.pendingMetrics else { return }
            self.pendingMetrics = nil
            if shouldInvalidate {
                self.invalidateIntrinsicContentSize()
            }
            self.onMetricsPublish?(latest)
        }
    }
}

/// Representable bridge wiring SwiftUI state to `BoundedComposerContainer`.
struct BoundedComposerEditorRepresentable: UIViewRepresentable {
    var text: String
    var selection: TextSelection?
    var isFocused: Bool
    var placeholder: String
    var accessibilityIdentifier: String
    var maximumLines: Int
    var reservedTrailingWidth: CGFloat
    var isActive: Bool
    var canSend: Bool
    var gate: (() -> Void)?
    var returnSendsEnabled: Bool
    var returnSendsPaused: Bool
    var listKeys: ComposerListKeys?
    var setText: (String) -> Void
    var setSelection: (TextSelection?) -> Void
    var setFocused: (Bool) -> Void
    var onReturnSend: () -> Void
    var onMetricsChange: (BoundedComposerMetrics) -> Void

    func makeCoordinator() -> Coordinator { Coordinator(parent: self) }

    func makeUIView(context: Context) -> BoundedComposerContainer {
        let container = BoundedComposerContainer(typography: Self.typography(from: context.environment))
        let coordinator = context.coordinator
        coordinator.container = container
        container.textView.delegate = coordinator
        container.onMetricsPublish = { [weak coordinator] metrics in
            coordinator?.parent.onMetricsChange(metrics)
        }
        container.textView.onReturnSend = { [weak coordinator] in
            coordinator?.handleReturnSend()
        }
        apply(to: container, coordinator: coordinator, environment: context.environment, initial: true)
        return container
    }

    func updateUIView(_ container: BoundedComposerContainer, context: Context) {
        let coordinator = context.coordinator
        coordinator.parent = self
        coordinator.isUpdatingUIView = true
        defer { coordinator.isUpdatingUIView = false }
        container.updateCount += 1
        apply(to: container, coordinator: coordinator, environment: context.environment, initial: false)
    }

    /// O(1) parent sizing contract: returns finite committed dimensions with zero TextKit work.
    func sizeThatFits(_ proposal: ProposedViewSize, uiView container: BoundedComposerContainer, context: Context) -> CGSize? {
        container.parentSizeThatFits(proposal)
    }

    private static func typography(from env: EnvironmentValues) -> BoundedComposerTypography {
        BoundedComposerTypography(
            dynamicTypeSize: env.dynamicTypeSize,
            legibilityWeight: env.legibilityWeight,
            fontDesign: StyleSpec.current.fontDesign,
            displayScale: env.displayScale
        )
    }

    private func apply(to container: BoundedComposerContainer, coordinator: Coordinator, environment env: EnvironmentValues, initial: Bool) {
        let textView = container.textView
        let typography = Self.typography(from: env)
        let textColor: UIColor = AppStyle.current.usesBeautifulUI ? UIColor(env.buiTheme.colors.ink) : .label
        let tintColor = UIColor(Theme.accent)
        let isEnabled = env.isEnabled
        let effectivelyActive = isActive && container.isSceneActive

        container.updateTypographyIfNeeded(typography)
        container.maximumLines = maximumLines
        container.reservedTrailingWidth = reservedTrailingWidth
        container.isFocusedState = isFocused

        let becameActive = !container.isActive && isActive
        container.isActive = isActive
        if !effectivelyActive {
            // Reset tracked selection while parked (e.g. full-page editor is open) so return restores cursor.
            coordinator.lastPublishedSelection = nil
            coordinator.pendingPublishedTexts.removeAll()
        }

        // Visual & accessibility attributes (only mutate when changed to avoid UIKit relayout churn).
        if textView.accessibilityIdentifier != accessibilityIdentifier {
            textView.accessibilityIdentifier = accessibilityIdentifier
        }
        if textView.accessibilityLabel != placeholder {
            textView.accessibilityLabel = placeholder
        }
        if textView.textColor != textColor {
            textView.textColor = textColor
        }
        if textView.tintColor != tintColor {
            textView.tintColor = tintColor
        }
        let targetAlignment = uiTextAlignment(env.multilineTextAlignment, direction: textView.effectiveUserInterfaceLayoutDirection)
        if textView.textAlignment != targetAlignment {
            textView.textAlignment = targetAlignment
        }

        // Avoid mutating `textView.accessibilityTraits`: writing it statically overrides UIKit's dynamic
        // editing/keyboard-focus traits on `UITextView`.
        if textView.isEditable != isEnabled {
            textView.isEditable = isEnabled
            textView.isSelectable = isEnabled
        }

        textView.listKeys = listKeys
        textView.returnSendsEnabled = returnSendsEnabled
        textView.returnSendsPaused = returnSendsPaused
        let targetReturnKey: UIReturnKeyType = returnSendsEnabled ? .send : .default
        if textView.returnKeyType != targetReturnKey {
            textView.returnKeyType = targetReturnKey
            if textView.isFirstResponder {
                textView.reloadInputViews()
            }
        }

        // Never overwrite `textView.text` or `selectedRange` while IME composition has marked text,
        // while SwiftUI is echoing our own in-flight typed text back, or while inactive (full-page sheet up,
        // dictation bar covering, or background).
        if effectivelyActive, textView.markedTextRange == nil {
            let currentUIText = textView.text ?? ""
            let desiredSelection = selection?.fitting(text)

            if let echoIndex = coordinator.pendingPublishedTexts.lastIndex(of: text) {
                coordinator.pendingPublishedTexts.removeFirst(echoIndex + 1)
                coordinator.lastIncomingText = text
                if coordinator.pendingPublishedTexts.isEmpty {
                    coordinator.lastIncomingSelection = desiredSelection
                }
            } else if currentUIText != text {
                coordinator.pendingPublishedTexts.removeAll()
                coordinator.isApplyingExternalUpdate = true
                textView.text = text
                let targetRange: NSRange
                if let explicit = BoundedComposerSelection.nsRange(from: desiredSelection, in: text) {
                    targetRange = explicit
                } else {
                    let end = (text as NSString).length
                    targetRange = NSRange(location: text.isEmpty ? 0 : end, length: 0)
                }
                textView.selectedRange = targetRange
                if !textView.isFirstResponder {
                    container.pendingExternalSelection = targetRange
                }
                coordinator.isApplyingExternalUpdate = false
                coordinator.lastIncomingText = text
                coordinator.lastIncomingSelection = desiredSelection
                coordinator.lastPublishedText = text
                coordinator.lastPublishedSelection = desiredSelection
                container.currentText = text
                container.draftRevision &+= 1
            } else if initial {
                container.currentText = text
                coordinator.lastIncomingText = text
                coordinator.lastIncomingSelection = desiredSelection
                coordinator.lastPublishedText = text
                if let targetRange = BoundedComposerSelection.nsRange(from: desiredSelection, in: text),
                   textView.selectedRange != targetRange {
                    coordinator.isApplyingExternalUpdate = true
                    textView.selectedRange = targetRange
                    if !textView.isFirstResponder {
                        container.pendingExternalSelection = targetRange
                    }
                    coordinator.isApplyingExternalUpdate = false
                    coordinator.lastPublishedSelection = desiredSelection
                }
            } else if coordinator.pendingPublishedTexts.isEmpty,
                      let desired = desiredSelection,
                      becameActive || (desired != coordinator.lastIncomingSelection && desired != coordinator.lastPublishedSelection),
                      let targetRange = BoundedComposerSelection.nsRange(from: desired, in: text),
                      textView.selectedRange != targetRange {
                coordinator.isApplyingExternalUpdate = true
                textView.selectedRange = targetRange
                if !textView.isFirstResponder {
                    container.pendingExternalSelection = targetRange
                }
                coordinator.isApplyingExternalUpdate = false
                coordinator.lastIncomingSelection = desired
                coordinator.lastPublishedSelection = desired
            } else if coordinator.pendingPublishedTexts.isEmpty {
                coordinator.lastIncomingText = text
                coordinator.lastIncomingSelection = desiredSelection
            }
        }

        // Synchronize programmatic focus transitions without racing user taps, `Keyboard.dismiss()`, or mutating SwiftUI state synchronously.
        if isFocused {
            coordinator.pendingBeginEditingSync = false
        } else {
            coordinator.pendingEndEditingSync = false
        }
        if !coordinator.pendingBeginEditingSync && !coordinator.pendingEndEditingSync {
            let wantsFocus = isFocused && effectivelyActive
            let shouldSyncFocus = wantsFocus != coordinator.lastRequestedFocus
                || (wantsFocus && becameActive && !textView.isFirstResponder)
                || (!wantsFocus && textView.isFirstResponder)
            if shouldSyncFocus {
                coordinator.lastRequestedFocus = wantsFocus
                if wantsFocus {
                    container.scheduleFocusTransition(focused: true, retriesRemaining: 12)
                } else {
                    container.scheduleFocusTransition(focused: false)
                }
            }
        }

        // Reconcile bounded measurement if inputs changed (no-op when unchanged or inactive).
        container.reconcileMeasurementIfNeeded()
    }

    private func uiTextAlignment(_ alignment: TextAlignment, direction: UIUserInterfaceLayoutDirection) -> NSTextAlignment {
        switch alignment {
        case .leading: return .natural
        case .center: return .center
        case .trailing: return direction == .rightToLeft ? .left : .right
        }
    }

    @MainActor final class Coordinator: NSObject, UITextViewDelegate {
        var parent: BoundedComposerEditorRepresentable
        weak var container: BoundedComposerContainer?
        var isUpdatingUIView = false
        var isApplyingExternalUpdate = false
        var lastIncomingText: String = ""
        var lastIncomingSelection: TextSelection?
        var lastPublishedText: String = ""
        var lastPublishedSelection: TextSelection?
        var pendingPublishedTexts: [String] = []
        var lastRequestedFocus: Bool = false
        var pendingBeginEditingSync: Bool = false
        var pendingEndEditingSync: Bool = false

        init(parent: BoundedComposerEditorRepresentable) {
            self.parent = parent
        }

        func handleReturnSend() {
            switch ReturnSends.outcome(canSend: parent.canSend, gated: parent.gate != nil) {
            case .send:
                parent.onReturnSend()
            case .gate:
                parent.gate?()
            case .nothing:
                break
            }
        }

        func textView(_ textView: UITextView, shouldChangeTextIn range: NSRange, replacementText text: String) -> Bool {
            guard let composerView = textView as? ComposerTextView else { return true }
            let composing = TypedText.composing(composerView)

            // Fallback hardware Tab pick when `@` list is open.
            if text == "\t", let listKeys = parent.listKeys, MentionMenuKeys.hardwareKeyboard, !composing,
               listKeys.press(.pick) {
                return false
            }

            // Software Return (or hardware Return not intercepted in `pressesBegan`): single send path.
            if text == "\n" {
                let allowed = composerView.allowNextLineBreak
                composerView.allowNextLineBreak = false
                if !allowed, !composing, !ComposerTextView.hardwareLineBreakKeyHeld {
                    if let listKeys = parent.listKeys, MentionMenuKeys.hardwareKeyboard,
                       listKeys.press(.pick) {
                        return false
                    }
                    if parent.returnSendsEnabled, !parent.returnSendsPaused {
                        handleReturnSend()
                        return false
                    }
                }
            }
            return true
        }

        func textViewDidChange(_ textView: UITextView) {
            guard !isApplyingExternalUpdate, let container else { return }
            // Materialize native UTF-8 storage so String.Index values in `TextSelection` always match SwiftUI's `String` encoding.
            let raw = textView.text ?? ""
            let updated = String(decoding: raw.utf8, as: UTF8.self)
            container.currentText = updated
            container.draftRevision &+= 1
            lastPublishedText = updated

            if parent.text != updated {
                pendingPublishedTexts.append(updated)
                if pendingPublishedTexts.count > 64 {
                    pendingPublishedTexts.removeFirst(pendingPublishedTexts.count - 64)
                }
                parent.setText(updated)
            }
            if textView.markedTextRange == nil, parent.isActive {
                let nextSelection = BoundedComposerSelection.textSelection(from: textView.selectedRange, in: updated)
                lastPublishedSelection = nextSelection
                parent.setSelection(nextSelection)
            }
            container.reconcileMeasurementIfNeeded()
        }

        func textViewDidChangeSelection(_ textView: UITextView) {
            guard !isApplyingExternalUpdate, !isUpdatingUIView, textView.markedTextRange == nil, parent.isActive else { return }
            guard let container, !container.isRestoringFocusSelection, container.pendingExternalSelection == nil else { return }
            let raw = textView.text ?? ""
            // During text edits, `textViewDidChange` fires immediately after and publishes text + selection together.
            guard raw == container.currentText else { return }
            let current = container.currentText
            let nextSelection = BoundedComposerSelection.textSelection(from: textView.selectedRange, in: current)
            guard nextSelection != lastPublishedSelection else { return }
            let revision = container.draftRevision
            DispatchQueue.main.async { [weak self] in
                guard let self, self.parent.isActive, self.container?.draftRevision == revision else { return }
                let safe = nextSelection?.fitting(current)
                self.lastPublishedSelection = safe
                if self.parent.selection != safe {
                    self.parent.setSelection(safe)
                }
            }
        }

        func textViewDidBeginEditing(_ textView: UITextView) {
            lastRequestedFocus = true
            pendingEndEditingSync = false
            pendingBeginEditingSync = true
            container?.cancelPendingFocusTransitions()
            container?.isFocusedState = true
            if let container, !container.isRestoringFocusSelection {
                container.pendingExternalSelection = nil
            }
            guard !parent.isFocused else {
                pendingBeginEditingSync = false
                return
            }
            // Defer SwiftUI focus state mutation until UIKit finishes `becomeFirstResponder()` and keyboard presentation.
            RunLoop.main.perform { [weak self] in
                guard let self else { return }
                guard self.lastRequestedFocus else {
                    self.pendingBeginEditingSync = false
                    return
                }
                if !self.parent.isFocused {
                    self.parent.setFocused(true)
                } else {
                    self.pendingBeginEditingSync = false
                }
            }
        }

        func textViewDidEndEditing(_ textView: UITextView) {
            lastRequestedFocus = false
            pendingBeginEditingSync = false
            container?.cancelPendingFocusTransitions()
            container?.isFocusedState = false
            guard parent.isFocused else {
                pendingEndEditingSync = false
                return
            }
            // Prevent synchronous `updateUIView` (e.g. from `KeyboardState.isUp` changing inside `resignFirstResponder()`)
            // from bouncing focus back up before the deferred `setFocused(false)` runs (#32104).
            pendingEndEditingSync = true
            RunLoop.main.perform { [weak self] in
                guard let self else { return }
                guard !self.lastRequestedFocus else {
                    self.pendingEndEditingSync = false
                    return
                }
                if self.parent.isFocused {
                    self.parent.setFocused(false)
                } else {
                    self.pendingEndEditingSync = false
                }
            }
        }
    }
}
#endif
