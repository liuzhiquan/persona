import { LengthMetrics } from '@kit.ArkUI';
import { scaledControlMinHeight } from '../core/VisualAccessibilityAudit';
import { Colors } from '../design/Colors';
import { tr } from '../design/Strings';
import { Tokens } from '../design/Tokens';
import { AssistantFeedModel } from '../models/AssistantFeed';
import { ClientModel } from '../models/ClientModel';
import { TaskStartRecovery } from '../models/TaskStartRecovery';
import { ResourceRow, Wire } from '../models/Wire';
import { TaskStartupQuestionCard } from './TaskStartupQuestionCard';
import { nativeEnvironment } from '../platform/NativeEnvironment';

@ComponentV2
export struct TaskTrayStartActions {
  @Require @Param model:ClientModel;
  @Require @Param feed:AssistantFeedModel;
  @Require @Param row:ResourceRow;
  @Event visible:()=>boolean=()=>false;
  @Local recovery:TaskStartRecovery=new TaskStartRecovery();
  private mounted:boolean=false;
  private bound:string='';
  aboutToAppear():void { this.mounted=true; this.openRow(); }
  aboutToDisappear():void { this.mounted=false; this.bound=''; this.recovery.close(); }
  @Monitor('row','feed.todos','feed.plans') openRow():void {
    if (!this.mounted) return;
    const key=this.row.key(), todo=this.feed.todo(this.row.id);
    const current=JSON.stringify([key,this.model.scope(),this.model.connectionGeneration(),Wire.text(todo,'start_error'),Wire.text(todo,'done_at'),Wire.text(todo,'reopened_at')]);
    if (this.bound===current) { this.recovery.observeNextAttempt(); return; }
    this.bound=current;
    this.recovery.open(this.model,this.feed,this.row,()=>this.mounted && this.visible() && this.row.key()===key);
  }
  private remove():void {
    if (!this.recovery.canAct('remove')) return;
    const id=this.recovery.id;
    const apply=():void=>{if (this.recovery.id===id) this.recovery.act('remove');};
    if (!this.recovery.confirmRemoval) {apply();return;}
    this.getUIContext().showAlertDialog({title:tr('task_recovery_remove_title'),message:this.recovery.title,
      primaryButton:{value:tr('cancel'),action:()=>{}},secondaryButton:{value:tr('remove'),action:apply}});
  }
  @Builder action(key:string,label:string) {
    Button(label,{type:ButtonType.Capsule}).fontSize(Tokens.typeSize('caption', nativeEnvironment.isCompactSlab)).minFontScale(Tokens.typeMinScale('caption')).maxFontScale(Tokens.typeMaxScale('caption'))
      .constraintSize({ minHeight: scaledControlMinHeight(Tokens.lineHeightCaption, nativeEnvironment.fontScale,
        Tokens.spaceS, Tokens.touch), maxWidth: '100%' })
      .labelStyle({ maxLines: 1, overflow: TextOverflow.Ellipsis })
      .padding({ left: Tokens.spaceM, right: Tokens.spaceM, top: Tokens.spaceS, bottom: Tokens.spaceS })
      .backgroundColor(key==='remove' ? Colors.control : Colors.action)
      .fontColor(key==='remove' ? Colors.ink : Colors.onAction).enabled(this.recovery.canAct(key==='remove'?'remove':'retry'))
      .onClick(()=>{if (key==='remove') this.remove();else this.recovery.act('retry',key==='retry-launcher'?this.recovery.alternative:'');})
      .id('action-tray.'+key)
  }
  build() {
    if (this.recovery.id && this.recovery.state!=='starting' && this.recovery.state!=='gone') Column({ space: Tokens.spaceS }) {
      if (this.recovery.question) TaskStartupQuestionCard({recovery:this.recovery,question:this.recovery.question!})
      if (this.recovery.alternative) this.action('retry-launcher',tr('task_recovery_instead').replace('{launcher}',this.recovery.alternative))
      Flex({
        wrap: FlexWrap.Wrap, alignItems: ItemAlign.Center, alignContent: FlexAlign.Center,
        space: { main: LengthMetrics.vp(Tokens.spaceS), cross: LengthMetrics.vp(Tokens.spaceS) }
      }) {
        this.action('retry',tr('retry'))
        this.action('remove',tr('remove'))
      }.width('100%')
      if (this.recovery.statusMessage() && !this.recovery.question) Text(tr(this.recovery.statusMessage())).fontSize(Tokens.typeSize('caption', nativeEnvironment.isCompactSlab)).minFontScale(Tokens.typeMinScale('caption')).maxFontScale(Tokens.typeMaxScale('caption')).fontColor(Colors.secondary)
    }.width('100%').padding({ left: 36, right: Tokens.spaceM, bottom: Tokens.spaceS }).alignItems(HorizontalAlign.Start)
  }
}
