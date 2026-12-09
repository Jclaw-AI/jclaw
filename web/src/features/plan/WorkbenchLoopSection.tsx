import React, {useState} from 'react';
import {Linking, Pressable, Text, View} from 'react-native';
import {colors} from '../../theme/tokens';
import {useI18n} from '../../i18n';
import {getWorkbenchDailyId} from '../../shared/api/endpoints';
import {
  WorkbenchGoalName,
  WorkbenchRefs,
  WorkbenchTask,
  devNotesMode,
  devNotesText,
  taskHierarchy,
} from '../../data/workbenchTask';
import {WorkbenchTaskSummary} from './WorkbenchTaskField';
import {WorkbenchRefsField} from './WorkbenchRefsField';
export function WorkbenchLoopSection({
  itemId,
  targetUser,
  task,
  goal,
  refs,
  demo,
  plan,
  hideTaskSummary,
}: {
  itemId: string;
  targetUser?: string;
  task?: WorkbenchTask | null;
  refs?: WorkbenchRefs | null;
  demo?: boolean;
  seriesId?: string;
  goal?: WorkbenchGoalName | null;
  plan?: {
    title: string;
    description?: string;
    deliverable?: string;
  };
  hideTaskSummary?: boolean;
}) {
  return (
    <View style={{gap: 10, marginTop: 4}}>
      {task ? (
        <View style={{gap: 6}}>
          {!hideTaskSummary ? <WorkbenchTaskSummary task={task} goal={goal} /> : null}
          {!demo && plan ? (
            <DevNotesButton task={task} goal={goal} planId={itemId} plan={plan} />
          ) : null}
        </View>
      ) : null}
      {!demo ? (
        <WorkbenchRefsField
          itemId={itemId}
          initial={refs}
          taskIssue={task?.issue}
          targetUser={targetUser}
        />
      ) : null}
    </View>
  );
}
function DevNotesButton({
  task,
  goal,
  planId,
  plan,
}: {
  task: WorkbenchTask;
  goal?: WorkbenchGoalName | null;
  planId: string;
  plan: {
    title: string;
    description?: string;
    deliverable?: string;
  };
}) {
  const {t} = useI18n();
  const [state, setState] = useState<
    '' | 'busy' | 'copied' | 'copied_task_only' | 'failed' | 'unavailable'
  >('');
  const [text, setText] = useState('');
  const h = taskHierarchy(task, null, goal);
  async function copy() {
    setState('busy');
    let mode: ReturnType<typeof devNotesMode>;
    try {
      mode = devNotesMode(await getWorkbenchDailyId(planId), false);
    } catch {
      mode = devNotesMode(null, true);
    }
    if (mode.kind === 'error') {
      setState('unavailable');
      setText('');
      return;
    }
    const out = devNotesText({
      labels: {
        project: t('plan.wbDevProject'),
        goal: t('plan.wbDevGoal'),
        task: t('plan.wbDevTask'),
        criteria: t('plan.wbDevCriteria'),
        plan: t('plan.wbDevPlan'),
        detail: t('plan.wbDevDetail'),
        deliverable: t('plan.wbDevDeliverable'),
        instruction: t('plan.wbDevInstruction'),
        instructionTaskOnly: t('plan.wbDevInstructionTaskOnly'),
      },
      projectName: h.projectName,
      goalTitle: h.goalTitle,
      task,
      dailyItemId: mode.kind === 'daily' ? mode.id : null,
      planTitle: plan.title,
      planDetail: plan.description,
      deliverable: plan.deliverable,
    });
    if (!out) {
      setState('unavailable');
      setText('');
      return;
    }
    setText(out);
    try {
      if (typeof navigator === 'undefined' || !navigator.clipboard?.writeText)
        throw new Error('no clipboard');
      await navigator.clipboard.writeText(out);
      setState(mode.kind === 'daily' ? 'copied' : 'copied_task_only');
    } catch {
      setState('failed');
    }
  }
  const note =
    state === 'copied'
      ? t('plan.wbDevNotesCopied')
      : state === 'copied_task_only'
        ? t('plan.wbDevNotesTaskOnly')
        : state === 'failed'
          ? t('plan.wbDevNotesCopyFailed')
          : state === 'unavailable'
            ? t('plan.wbDevNotesUnavailable')
            : t('plan.wbDevNotesHint');
  return (
    <View style={{gap: 4}}>
      <Pressable
        accessibilityRole="button"
        disabled={state === 'busy'}
        onPress={() => void copy()}
        style={{
          alignSelf: 'flex-start',
          paddingHorizontal: 12,
          paddingVertical: 6,
          borderRadius: 6,
          borderWidth: 1,
          borderColor: colors.brand,
          opacity: state === 'busy' ? 0.6 : 1,
        }}
      >
        <Text style={{color: colors.brand, fontSize: 12, fontWeight: '600'}}>
          {t('plan.wbDevNotesCopy')}
        </Text>
      </Pressable>
      <Text
        style={{
          fontSize: 11.5,
          color:
            state === 'unavailable'
              ? colors.red
              : state === 'copied_task_only'
                ? colors.orange
                : colors.muted,
        }}
      >
        {note}
      </Text>
      {state === 'failed' && text ? (
        <Text
          selectable
          style={{
            fontSize: 12,
            color: colors.text,
            padding: 8,
            backgroundColor: colors.surface2,
            borderRadius: 6,
          }}
        >
          {text}
        </Text>
      ) : null}
    </View>
  );
}
