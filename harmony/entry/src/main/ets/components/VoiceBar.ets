import { LengthMetrics } from '@kit.ArkUI';
import {
  computeVoiceBarLine,
  computeVoiceBarStatus,
  formatCallElapsed
} from '../core/VoiceBarLogic';
import type {
  VoiceBarAction,
  VoiceBarLineView,
  VoiceBarStatusView,
  VoiceCardSnapshot,
  VoiceOrbPhase,
  VoiceRunSnapshot
} from '../core/VoiceBarLogic';
import { Colors } from '../design/Colors';
import { ButtonStyles } from '../design/Controls';
import { IconActions } from '../design/IconActions';
import { Motion } from '../design/Motion';
import { PersonaSheetHeader } from '../design/NormalizedPrimitives';
import { PhoneStyle } from '../design/PhoneStyle';
import { tr } from '../design/Strings';
import { Symbols } from '../design/Symbols';
import { Tokens } from '../design/Tokens';
import { ClientModel } from '../models/ClientModel';
import { DeviceFeatures, DeviceVoiceLine, DeviceVoiceRun, deviceFeatures } from '../models/DeviceFeatures';
import { SpeechSetupSheet } from './SpeechSetupSheet';
import { Decision, ResourceRow, Wire } from '../models/Wire';
import { Haptics } from '../platform/Haptics';
import { HttpFailure } from '../platform/HubTransport';
import { NativeEnvironment, nativeEnvironment } from '../platform/NativeEnvironment';

@ComponentV2
export struct VoiceOrb {
  @Param phase: VoiceOrbPhase = 'listening';
  @Param audioLevel: number = 0;
  @Param pulseStep: number = 0;
  @Event onInterrupt: () => void = () => {};
  @Local private env: NativeEnvironment = nativeEnvironment;

  private coreColor(): ResourceColor {
    if (this.phase === 'speaking') return Colors.ai;
    if (this.phase === 'hearing') return Colors.positive;
    if (this.phase === 'working') return Colors.working;
    if (this.phase === 'connecting') return Colors.link;
    if (this.phase === 'muted' || this.phase === 'paused' || this.phase === 'ended') return Colors.secondary;
    return Colors.link;
  }

  private haloColor(): ResourceColor {
    if (this.phase === 'speaking') return Colors.aiWash;
    if (this.phase === 'hearing') return Colors.tealWash;
    if (this.phase === 'working') return Colors.workingWash;
    return Colors.selection;
  }

  private outerScale(): number {
    if (this.env.reduceMotion) return 1;
    if (this.phase === 'muted' || this.phase === 'paused' || this.phase === 'ended') return 0.92;
    const base = 1.0 + Math.min(0.45, Math.max(0, this.audioLevel) * 0.45);
    const pulse = (this.phase === 'speaking' || this.phase === 'connecting' || this.phase === 'working')
      ? (this.pulseStep % 2 === 0 ? 0.12 : 0)
      : 0;
    return Math.min(1.5, base + pulse);
  }

  build() {
    Button({ type: ButtonType.Circle }) {
      Stack({ alignContent: Alignment.Center }) {
        Circle()
          .width(28)
          .height(28)
          .fill(this.haloColor())
          .scale({ x: this.outerScale(), y: this.outerScale() })
          .animation(this.env.reduceMotion ? undefined : { duration: 180, curve: Curve.EaseInOut })
        Circle()
          .width(16)
          .height(16)
          .fill(this.coreColor())
          .scale({
            x: this.phase === 'speaking' && !this.env.reduceMotion ? 1.12 : 1,
            y: this.phase === 'speaking' && !this.env.reduceMotion ? 1.12 : 1
          })
          .animation(Motion.state(this.env.reduceMotion))
      }
      .width(34)
      .height(34)
    }
    .buttonStyle(ButtonStyleMode.TEXTUAL)
    .backgroundColor(Color.Transparent)
    .width(Tokens.touch)
    .height(Tokens.touch)
    .padding(0)
    .responseRegion(ButtonStyles.touchRegion(Tokens.touch))
    .accessibilityText(tr(this.phase === 'speaking' ? 'voicebar_interrupt_speech' : 'voicebar_orb_label'))
    .onClick(() => {
      Haptics.tap();
      if (this.phase === 'speaking') {
        this.onInterrupt();
      }
    })
    .id('voicebar.orb')
  }
}

@ComponentV2
export struct VoiceBar {
  @Require @Param model: ClientModel;
  @Param label: string = 'Persona';
  @Event onEnd: () => void = () => {};
  @Event onOpenSettings: (page: string, row: ResourceRow) => void = (_page: string, _row: ResourceRow): void => {};
  @Local private device: DeviceFeatures = deviceFeatures;
  @Local private env: NativeEnvironment = nativeEnvironment;
  @Local private pulseStep: number = 0;
  @Local private elapsedSeconds: number = 0;
  @Local private typingOpen: boolean = false;
  @Local private typedLine: string = '';
  @Local private captionsSheetOpen: boolean = false;
  @Local private timbreSheetOpen: boolean = false;
  @Local private speechSetupOpen: boolean = false;

  private ticker: number = -1;

  aboutToAppear(): void {
    this.syncElapsed();
    this.ticker = setInterval(() => {
      this.pulseStep = (this.pulseStep + 1) % 6;
      this.syncElapsed();
    }, 350);
    this.device.loadVoiceVoices(false).catch(() => {});
  }

  aboutToDisappear(): void {
    if (this.ticker !== -1) {
      clearInterval(this.ticker);
      this.ticker = -1;
    }
  }

  private syncElapsed(): void {
    if (this.device.voiceStartedAt > 0 && this.device.voiceActive) {
      this.elapsedSeconds = Math.max(0, Math.floor((Date.now() - this.device.voiceStartedAt) / 1000));
    } else {
      this.elapsedSeconds = 0;
    }
  }

  private runSnapshots(): VoiceRunSnapshot[] {
    return this.device.voiceRuns.map((run: DeviceVoiceRun): VoiceRunSnapshot => ({
      id: run.id,
      task: run.task,
      state: run.state,
      code: run.code,
      message: run.message,
      draft: run.draft,
      clearable: run.clearable,
      resendable: run.resendable,
      canResendNow: this.device.canResendVoiceRun(run.id)
    }));
  }

  private cardSnapshots(): VoiceCardSnapshot[] {
    const out: VoiceCardSnapshot[] = [];
    const pushIfNew = (d: Decision | undefined): void => {
      if (!d || out.some((item: VoiceCardSnapshot) => item.id === d.id)) return;
      let parsed: Record<string, Object> = {};
      try { parsed = Wire.parse(d.raw || '{}'); } catch (_) { parsed = {}; }
      const held = Wire.bool(parsed, 'supervisor_held');
      out.push({ id: d.id, kind: d.kind, answerableHere: !held });
    };
    pushIfNew(this.model.decision);
    for (const d of this.model.pendingDecisions) {
      pushIfNew(d);
    }
    return out;
  }

  private agentWorking(): boolean {
    const data = this.model.selected.data();
    const state = Wire.text(data, 'state');
    const status = Wire.text(data, 'status');
    return state === 'working' || status === 'working';
  }

  private agentCanInterrupt(): boolean {
    const data = this.model.selected.data();
    if (Wire.has(data, 'can_interrupt')) return Wire.bool(data, 'can_interrupt');
    return true;
  }

  @Computed get barLine(): VoiceBarLineView {
    return computeVoiceBarLine({
      voiceStatus: this.device.voiceStatus,
      voiceActive: this.device.voiceActive,
      muted: this.device.voiceMuted,
      held: this.device.voiceHeld,
      speaking: this.device.voiceSpeaking,
      hearing: this.device.voiceHearing,
      askingId: this.device.voiceAskingId,
      notice: this.device.voiceNoticeCode || this.device.voiceNotice,
      agentWorking: this.agentWorking(),
      agentCanInterrupt: this.agentCanInterrupt(),
      agentActivity: Wire.text(this.model.selected.data(), 'activity'),
      label: this.label || tr('persona'),
      runs: this.runSnapshots(),
      dismissedRunIds: this.device.voiceDismissedRuns,
      cards: this.cardSnapshots()
    });
  }

  @Computed get barStatus(): VoiceBarStatusView {
    const line = this.barLine;
    const working = line.kind === 'working' || line.kind === 'paused' || line.kind === 'waiting';
    return computeVoiceBarStatus(
      this.device.voiceStatus,
      this.device.voiceActive,
      this.device.voiceMuted,
      this.device.voiceHeld,
      this.device.voiceSpeaking,
      this.device.voiceHearing,
      working,
      this.device.voiceToolLabel
    );
  }

  private formattedStatusText(status: VoiceBarStatusView): string {
    const base = tr(status.textKey);
    if (status.toolLabel) return base.replace('{tool}', status.toolLabel);
    return base;
  }

  private formattedLineText(line: VoiceBarLineView): string {
    return tr(line.textKey)
      .replace('{label}', line.label)
      .replace('{quote}', line.quote)
      .replace('{activity}', line.quote);
  }

  private activeAudioLevel(status: VoiceBarStatusView): number {
    return status.orbPhase === 'speaking' ? this.device.voiceOutputLevel : this.device.voiceInputLevel;
  }

  private performAction(action: VoiceBarAction): void {
    Haptics.tap();
    if (action.kind === 'stop_agent') {
      this.model.stop(() => true);
      return;
    }
    if (action.kind === 'resend') {
      this.device.resendVoiceRun(action.runId, false);
      return;
    }
    if (action.kind === 'clear_and_send') {
      this.device.resendVoiceRun(action.runId, true);
      return;
    }
    if (action.kind === 'send_anyway') {
      this.device.resendVoiceRun(action.runId, false);
      return;
    }
    if (action.kind === 'return_plan') {
      this.device.dismissVoiceRun(action.runId);
      if (action.cardId) {
        const res = Wire.payload(['approve', 'feedback'], [false, action.feedback]);
        this.model.repo().call('/api/v1/interactions/' + encodeURIComponent(action.cardId) + '/resolve', 'POST', res)
          .then(() => this.model.refreshDecisions())
          .catch((error: Error) => {
            if (error instanceof HttpFailure && error.status === 410) {
              this.model.refreshDecisions().catch(() => {});
            }
          });
      }
      return;
    }
    if (action.kind === 'dismiss') {
      this.device.dismissVoiceRun(action.runId);
    }
  }

  private sendTypedLine(): void {
    const text = this.typedLine.trim();
    if (!text) return;
    Haptics.tap();
    if (this.device.sayVoiceText(text)) {
      this.typedLine = '';
      this.typingOpen = false;
    }
  }

  private currentTimbreLabel(): string {
    const id = this.device.voiceTimbre || this.device.voiceDefaultTimbre;
    const idx = this.device.voiceVoiceIds.indexOf(id);
    if (idx >= 0 && idx < this.device.voiceVoiceNames.length) return this.device.voiceVoiceNames[idx];
    return id || tr('voicebar_timbre_default');
  }

  @Builder moreMenu() {
    Menu() {
      MenuItem({ content: tr('voicebar_type_a_line') })
        .onClick(() => {
          Haptics.tap();
          this.typingOpen = !this.typingOpen;
        })
        .id('voicebar.menu.type_line')
      MenuItem({ content: tr('voicebar_all_captions') })
        .onClick(() => {
          Haptics.tap();
          this.captionsSheetOpen = true;
        })
        .id('voicebar.menu.captions')
      MenuItem({ content: tr('voicebar_timbre_menu').replace('{name}', this.currentTimbreLabel()) })
        .onClick(() => {
          Haptics.tap();
          this.device.loadVoiceVoices(true).catch(() => {});
          this.timbreSheetOpen = true;
        })
        .id('voicebar.menu.timbre')
    }
  }

  @Builder captionsSheetContent() {
    Column({ space: Tokens.gap }) {
      PersonaSheetHeader({
        title: tr('voicebar_captions_title'),
        subtitle: this.device.voiceBoundTitle || this.label,
        onClose: () => { this.captionsSheetOpen = false; }
      })
      if (this.device.voiceCaptions.length === 0) {
        Column({ space: Tokens.spaceS }) {
          Text(tr('voice_transcript_empty'))
            .fontSize(Tokens.typeSize('secondary', this.env.isCompactSlab))
            .minFontScale(Tokens.typeMinScale('secondary'))
            .maxFontScale(Tokens.typeMaxScale('secondary'))
            .fontColor(Colors.secondary)
        }
        .width('100%')
        .padding(Tokens.page)
      } else {
        List({ space: Tokens.spaceS }) {
          ForEach(this.device.voiceCaptions, (line: DeviceVoiceLine) => {
            ListItem() {
              Column({ space: Tokens.fine }) {
                Text(tr(line.role === 'user' ? 'voice_you' : 'voice_assistant'))
                  .fontSize(Tokens.typeSize('caption', this.env.isCompactSlab))
                  .minFontScale(Tokens.typeMinScale('caption'))
                  .maxFontScale(Tokens.typeMaxScale('caption'))
                  .fontWeight(FontWeight.Medium)
                  .fontColor(line.role === 'user' ? Colors.link : Colors.secondary)
                  .width('100%')
                Text(line.text)
                  .fontSize(Tokens.typeSize('bodyReading', this.env.isCompactSlab))
                  .minFontScale(Tokens.typeMinScale('bodyReading'))
                  .maxFontScale(Tokens.typeMaxScale('bodyReading'))
                  .lineHeight(Tokens.typeLineHeightVp('bodyReading', this.env.fontScale, this.env.isCompactSlab))
                  .fontColor(Colors.ink)
                  .copyOption(CopyOptions.LocalDevice)
                  .width('100%')
              }
              .width('100%')
              .padding(Tokens.inset)
              .backgroundColor(Colors.surface)
              .borderRadius(Tokens.radiusCard)
            }
          }, (line: DeviceVoiceLine) => line.id + ':' + (line.final ? '1' : '0') + ':' + String(line.text.length))
        }
        .width('100%')
        .layoutWeight(1)
        .padding({ left: Tokens.page, right: Tokens.page, bottom: Tokens.page })
      }
    }
    .width('100%')
    .height('100%')
    .backgroundColor(Colors.sheetBackground)
    .id('voicebar.captions.sheet')
  }

  @Builder speechSetupSheetContent() {
    if (this.device.voiceCallsOffer) {
      SpeechSetupSheet({
        offer: this.device.voiceCallsOffer,
        onSubmit: async (key: string): Promise<void> => {
          await this.device.submitCallsSpeechSetup(key);
        },
        onDone: () => {
          this.speechSetupOpen = false;
        },
        onClose: () => {
          this.speechSetupOpen = false;
        }
      })
    }
  }

  @Builder timbreSheetContent() {
    Column({ space: Tokens.gap }) {
      PersonaSheetHeader({
        title: tr('voicebar_timbre_title'),
        subtitle: this.device.voiceModel || tr('voice'),
        onClose: () => { this.timbreSheetOpen = false; }
      })
      if (this.device.voiceVoicesState === 'loading') {
        Row({ space: Tokens.gap }) {
          LoadingProgress().width(24).height(24).color(Colors.link)
          Text(tr('voicebar_timbre_loading'))
            .fontSize(Tokens.typeSize('secondary', this.env.isCompactSlab))
            .minFontScale(Tokens.typeMinScale('secondary'))
            .maxFontScale(Tokens.typeMaxScale('secondary'))
            .fontColor(Colors.secondary)
        }
        .width('100%')
        .padding(Tokens.page)
      } else if (this.device.voiceVoicesState === 'failed') {
        Column({ space: Tokens.gap }) {
          Text(tr('voicebar_timbre_failed'))
            .fontSize(Tokens.typeSize('secondary', this.env.isCompactSlab))
            .minFontScale(Tokens.typeMinScale('secondary'))
            .maxFontScale(Tokens.typeMaxScale('secondary'))
            .fontColor(Colors.danger)
          Button(tr('retry'))
            .attributeModifier(ButtonStyles.secondary)
            .onClick(() => { this.device.loadVoiceVoices(true).catch(() => {}); })
            .id('voicebar.timbre.retry')
        }
        .width('100%')
        .padding(Tokens.page)
      } else if (this.device.voiceVoiceIds.length === 0) {
        Text(tr('voicebar_timbre_empty'))
          .fontSize(Tokens.typeSize('secondary', this.env.isCompactSlab))
          .minFontScale(Tokens.typeMinScale('secondary'))
          .maxFontScale(Tokens.typeMaxScale('secondary'))
          .fontColor(Colors.secondary)
          .padding(Tokens.page)
      } else {
        List({ space: Tokens.spaceXs }) {
          ForEach(this.device.voiceVoiceIds, (voiceId: string, idx: number) => {
            ListItem() {
              Button({ type: ButtonType.Normal }) {
                Row({ space: Tokens.gap }) {
                  Text(idx < this.device.voiceVoiceNames.length ? this.device.voiceVoiceNames[idx] : voiceId)
                    .fontSize(Tokens.typeSize('bodyUi', this.env.isCompactSlab))
                    .minFontScale(Tokens.typeMinScale('bodyUi'))
                    .maxFontScale(Tokens.typeMaxScale('bodyUi'))
                    .fontColor(Colors.ink)
                    .layoutWeight(1)
                    .textAlign(TextAlign.Start)
                  if ((this.device.voiceTimbre || this.device.voiceDefaultTimbre) === voiceId) {
                    SymbolGlyph(Symbols.check)
                      .fontSize('18vp')
                      .fontColor([Colors.link])
                  }
                }
                .width('100%')
                .padding({ left: Tokens.page, right: Tokens.page, top: Tokens.inset, bottom: Tokens.inset })
              }
              .buttonStyle(ButtonStyleMode.TEXTUAL)
              .backgroundColor(Colors.surface)
              .borderRadius(Tokens.radiusCard)
              .constraintSize({ minHeight: Tokens.touch })
              .width('100%')
              .onClick(() => {
                Haptics.selection();
                this.device.changeVoiceTimbre(voiceId).catch(() => {});
                this.timbreSheetOpen = false;
              })
              .id('voicebar.timbre.option.' + voiceId)
            }
          }, (voiceId: string) => voiceId + ':' + ((this.device.voiceTimbre || this.device.voiceDefaultTimbre) === voiceId ? '1' : '0'))
        }
        .width('100%')
        .layoutWeight(1)
        .padding({ left: Tokens.page, right: Tokens.page, bottom: Tokens.page })
      }
    }
    .width('100%')
    .height('100%')
    .backgroundColor(Colors.sheetBackground)
    .id('voicebar.timbre.sheet')
  }

  build() {
    Column({ space: Tokens.spaceS }) {
      // Top control row: Mute, Animated VoiceOrb, Status + Timer, Interrupt, More, End
      Row({ space: Tokens.spaceXs }) {
        Button({ type: ButtonType.Circle }) {
          SymbolGlyph(IconActions.symbol(this.device.voiceMuted ? 'voice_unmute' : 'voice_mute'))
            .fontSize(Tokens.symbolFont)
            .fontColor([this.device.voiceMuted ? Colors.link : Colors.ink])
        }
        .buttonStyle(ButtonStyleMode.TEXTUAL)
        .width(Tokens.touch)
        .height(Tokens.touch)
        .padding(0)
        .backgroundColor(this.device.voiceMuted ? Colors.selection : Color.Transparent)
        .responseRegion(ButtonStyles.touchRegion(Tokens.touch))
        .accessibilityText(tr(this.device.voiceMuted ? 'voice_unmute' : 'voice_mute'))
        .onClick(() => {
          Haptics.tap();
          this.device.setVoiceMuted(!this.device.voiceMuted);
        })
        .id('voicebar.mute')

        VoiceOrb({
          phase: this.barStatus.orbPhase,
          audioLevel: this.activeAudioLevel(this.barStatus),
          pulseStep: this.pulseStep,
          onInterrupt: () => this.device.interrupt()
        })

        Column({ space: 2 }) {
          Text(this.formattedStatusText(this.barStatus))
            .fontSize(Tokens.typeSize('secondary', this.env.isCompactSlab))
            .minFontScale(Tokens.typeMinScale('secondary'))
            .maxFontScale(Tokens.typeMaxScale('secondary'))
            .fontWeight(FontWeight.Medium)
            .fontColor(Colors.ink)
            .maxLines(1)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
            .id('voicebar.status')
          Text(formatCallElapsed(this.elapsedSeconds))
            .fontSize(Tokens.typeSize('caption', this.env.isCompactSlab))
            .minFontScale(Tokens.typeMinScale('caption'))
            .maxFontScale(Tokens.typeMaxScale('caption'))
            .fontFeature(Tokens.tabularNumerals)
            .fontColor(Colors.secondary)
            .maxLines(1)
            .id('voicebar.timer')
        }
        .layoutWeight(1)
        .alignItems(HorizontalAlign.Start)

        if (this.device.voiceSpeaking) {
          Button({ type: ButtonType.Circle }) {
            SymbolGlyph(IconActions.symbol('voice_interrupt'))
              .fontSize('15vp')
              .fontColor([Colors.ink])
          }
          .buttonStyle(ButtonStyleMode.TEXTUAL)
          .width(Tokens.touch)
          .height(Tokens.touch)
          .padding(0)
          .backgroundColor(Colors.control)
          .responseRegion(ButtonStyles.touchRegion(Tokens.touch))
          .accessibilityText(tr('voice_interrupt'))
          .onClick(() => {
            Haptics.tap();
            this.device.interrupt();
          })
          .id('voicebar.interrupt')
        }

        Button({ type: ButtonType.Circle }) {
          Row({ space: 3 }) {
            Circle().width(4).height(4).fill(Colors.ink)
            Circle().width(4).height(4).fill(Colors.ink)
            Circle().width(4).height(4).fill(Colors.ink)
          }
          .accessibilityLevel('no')
        }
        .buttonStyle(ButtonStyleMode.TEXTUAL)
        .width(Tokens.touch)
        .height(Tokens.touch)
        .padding(0)
        .backgroundColor(Color.Transparent)
        .responseRegion(ButtonStyles.touchRegion(Tokens.touch))
        .accessibilityText(tr('more'))
        .bindMenu(this.moreMenu)
        .id('voicebar.more')

        Button({ type: ButtonType.Circle }) {
          SymbolGlyph(IconActions.symbol('voice_end'))
            .fontSize('18vp')
            .fontColor([Colors.onAction])
        }
        .buttonStyle(ButtonStyleMode.EMPHASIZED)
        .backgroundColor(Colors.danger)
        .width(Tokens.touch)
        .height(Tokens.touch)
        .padding(0)
        .responseRegion(ButtonStyles.touchRegion(Tokens.touch))
        .accessibilityText(tr('voice_end'))
        .onClick(() => {
          Haptics.warning();
          this.device.endVoice().catch(() => {});
          this.onEnd();
        })
        .id('voicebar.end')
      }
      .width('100%')
      .alignItems(VerticalAlign.Center)

      // Second line: live run/conversation status + voiceRuns action buttons
      Column({ space: Tokens.spaceXs }) {
        Text(this.formattedLineText(this.barLine))
          .fontSize(Tokens.typeSize('caption', this.env.isCompactSlab))
          .minFontScale(Tokens.typeMinScale('caption'))
          .maxFontScale(Tokens.typeMaxScale('caption'))
          .fontColor(
            ['needs_tap', 'asking', 'not_sent', 'offline'].includes(this.barLine.kind)
              ? Colors.ink
              : Colors.secondary
          )
          .maxLines(3)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
          .width('100%')
          .id('voicebar.line')

        if (this.device.voiceNotice && !['machine_offline', 'text_not_sent'].includes(this.device.voiceNoticeCode)) {
          Text(this.device.voiceNotice)
            .fontSize(Tokens.typeSize('caption', this.env.isCompactSlab))
            .minFontScale(Tokens.typeMinScale('caption'))
            .maxFontScale(Tokens.typeMaxScale('caption'))
            .fontColor(Colors.danger)
            .maxLines(2)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
            .width('100%')
            .id('voicebar.notice')
          if (!this.device.canStartVoice() && !this.model.demo && this.device.voiceCallsOffer) {
            Button(tr('speech_setup_button').replace('{service}', this.device.voiceCallsOffer.name), { type: ButtonType.Capsule })
              .constraintSize({ minHeight: 34 })
              .padding({ left: Tokens.spaceM, right: Tokens.spaceM, top: 6, bottom: 6 })
              .responseRegion(ButtonStyles.barTouchRegion(34))
              .backgroundColor(Colors.selection)
              .fontColor(Colors.link)
              .fontSize(Tokens.typeSize('caption', this.env.isCompactSlab))
              .minFontScale(Tokens.typeMinScale('caption'))
              .maxFontScale(Tokens.typeMaxScale('caption'))
              .fontWeight(FontWeight.Medium)
              .onClick(() => {
                Haptics.tap();
                this.speechSetupOpen = true;
              })
              .id('voicebar.notice.speech_setup')
          } else if (this.device.voiceSettingsDestination()) {
            Button(tr('open_settings'), { type: ButtonType.Capsule })
              .constraintSize({ minHeight: 34 })
              .padding({ left: Tokens.spaceM, right: Tokens.spaceM, top: 6, bottom: 6 })
              .responseRegion(ButtonStyles.barTouchRegion(34))
              .backgroundColor(Colors.selection)
              .fontColor(Colors.link)
              .fontSize(Tokens.typeSize('caption', this.env.isCompactSlab))
              .minFontScale(Tokens.typeMinScale('caption'))
              .maxFontScale(Tokens.typeMaxScale('caption'))
              .fontWeight(FontWeight.Medium)
              .onClick(() => {
                Haptics.tap();
                const target = this.device.voiceSettingsDestination();
                if (target) this.onOpenSettings(target.page, target.row);
              })
              .id('voicebar.notice.settings')
          }
        } else if (!this.device.canStartVoice() && !this.model.demo && this.device.voiceCallsOffer &&
          this.device.voiceStatus === 'voice_needs_setup') {
          Button(tr('speech_setup_button').replace('{service}', this.device.voiceCallsOffer.name), { type: ButtonType.Capsule })
            .constraintSize({ minHeight: 34 })
            .padding({ left: Tokens.spaceM, right: Tokens.spaceM, top: 6, bottom: 6 })
            .responseRegion(ButtonStyles.barTouchRegion(34))
            .backgroundColor(Colors.selection)
            .fontColor(Colors.link)
            .fontSize(Tokens.typeSize('caption', this.env.isCompactSlab))
            .minFontScale(Tokens.typeMinScale('caption'))
            .maxFontScale(Tokens.typeMaxScale('caption'))
            .fontWeight(FontWeight.Medium)
            .onClick(() => {
              Haptics.tap();
              this.speechSetupOpen = true;
            })
            .id('voicebar.offer.speech_setup')
        }

        if (this.barLine.actions.length > 0) {
          Flex({ wrap: FlexWrap.Wrap, space: { main: LengthMetrics.vp(Tokens.spaceS), cross: LengthMetrics.vp(Tokens.spaceXs) } }) {
            ForEach(this.barLine.actions, (action: VoiceBarAction) => {
              Button(
                action.kind === 'stop_agent'
                  ? tr(action.labelKey).replace('{label}', this.label || tr('persona'))
                  : tr(action.labelKey),
                { type: ButtonType.Capsule }
              )
                .constraintSize({ minHeight: 34 })
                .padding({ left: Tokens.spaceM, right: Tokens.spaceM, top: 6, bottom: 6 })
                .responseRegion(ButtonStyles.barTouchRegion(34))
                .fontSize(Tokens.typeSize('caption', this.env.isCompactSlab))
                .minFontScale(Tokens.typeMinScale('caption'))
                .maxFontScale(Tokens.typeMaxScale('caption'))
                .fontWeight(FontWeight.Medium)
                .backgroundColor(action.kind === 'stop_agent' ? Colors.dangerWash : action.kind === 'dismiss' ? Colors.control : Colors.selection)
                .fontColor(action.kind === 'stop_agent' ? Colors.danger : action.kind === 'dismiss' ? Colors.secondary : Colors.link)
                .onClick(() => this.performAction(action))
                .id('voicebar.action.' + action.kind)
            }, (action: VoiceBarAction) => action.id + ':' + action.kind)
          }
          .width('100%')
        }
      }
      .width('100%')
      .padding({ left: Tokens.spaceS, right: Tokens.spaceS })

      // Inline "Type a Line" (`say()`) input row
      if (this.typingOpen) {
        Row({ space: Tokens.spaceXs }) {
          TextInput({ text: this.typedLine, placeholder: tr('voicebar_type_placeholder') })
            .layoutWeight(1)
            .constraintSize({ minHeight: Tokens.touch })
            .fontSize(Tokens.typeSize('bodyUi', this.env.isCompactSlab))
            .minFontScale(Tokens.typeMinScale('bodyUi'))
            .maxFontScale(Tokens.typeMaxScale('bodyUi'))
            .fontColor(Colors.ink)
            .placeholderColor(Colors.tertiary)
            .backgroundColor(Colors.control)
            .borderRadius(Tokens.radiusCapsule)
            .padding({ left: Tokens.spaceM, right: Tokens.spaceM })
            .onChange((val: string) => { this.typedLine = val; })
            .onSubmit(() => this.sendTypedLine())
            .id('voicebar.type.input')
          Button({ type: ButtonType.Circle }) {
            SymbolGlyph(Symbols.send).fontSize('16vp').fontColor([Colors.onAction])
          }
          .attributeModifier(ButtonStyles.iconPrimary)
          .enabled(this.typedLine.trim().length > 0)
          .accessibilityText(tr('send'))
          .onClick(() => this.sendTypedLine())
          .id('voicebar.type.send')
        }
        .width('100%')
        .padding({ left: Tokens.spaceXs, right: Tokens.spaceXs })
      }

      // Dedicated zero-size sheet hosts (never chained .bindSheet)
      Column().width(0).height(0).bindSheet($$this.captionsSheetOpen, this.captionsSheetContent(), {
        height: SheetSize.LARGE,
        detents: [SheetSize.MEDIUM, SheetSize.LARGE],
        dragBar: true,
        showClose: false,
        backgroundColor: Colors.sheetBackground,
        onDisappear: () => { this.captionsSheetOpen = false; }
      })
      Column().width(0).height(0).bindSheet($$this.timbreSheetOpen, this.timbreSheetContent(), {
        height: SheetSize.MEDIUM,
        detents: [SheetSize.MEDIUM, SheetSize.LARGE],
        dragBar: true,
        showClose: false,
        backgroundColor: Colors.sheetBackground,
        onDisappear: () => { this.timbreSheetOpen = false; }
      })
      Column().width(0).height(0).bindSheet($$this.speechSetupOpen, this.speechSetupSheetContent(), {
        height: SheetSize.LARGE,
        showClose: false,
        backgroundColor: Colors.sheetBackground,
        onDisappear: () => { this.speechSetupOpen = false; }
      })
    }
    .width('100%')
    .padding({ left: Tokens.spaceS, right: Tokens.spaceS, top: Tokens.spaceS, bottom: Tokens.spaceS })
    .backgroundColor(Colors.surface)
    .backgroundBlurStyle(Colors.styleID === 'glass' ? BlurStyle.COMPONENT_THICK : BlurStyle.NONE)
    .borderRadius(25)
    .border({
      width: PhoneStyle.surfaceEdgeWidth(0.75),
      color: PhoneStyle.floatingBorder(this.env.dark),
      radius: 25
    })
    .shadow(PhoneStyle.floatingElevation(this.env.dark))
    .id('voicebar.root')
  }
}
