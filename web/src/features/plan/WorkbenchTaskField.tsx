import React from 'react';
import {Linking, Pressable, Text, View} from 'react-native';
import {colors} from '../../theme/tokens';
import {useI18n} from '../../i18n';
import {
  WorkbenchGoalName,
  WorkbenchTask,
  taskHierarchy,
  workbenchDay,
  workbenchIssueLink,
} from '../../data/workbenchTask';
export function WorkbenchTaskSummary({
  task,
  missing,
  goal,
  goals,
}: {
  task?: WorkbenchTask | null;
  missing?: boolean;
  goal?: WorkbenchGoalName | null;
  goals?: WorkbenchGoalName[] | null;
}) {
  const {t} = useI18n();
  if (!task) return null;
  const kind = task.kind === 'development' ? t('plan.wbKindDev') : t('plan.wbKindNonCode');
  const h = taskHierarchy(task, goals, goal);
  const due = workbenchDay(task.due_at);
  const row = (k: string, v: React.ReactNode) => (
    <View style={{flexDirection: 'row', gap: 8}}>
      <Text style={{width: 64, fontSize: 12, color: colors.muted}}>{k}</Text>
      <View style={{flex: 1, minWidth: 0}}>{v}</View>
    </View>
  );
  const pending = (
    <Text style={{fontSize: 12.5, color: colors.muted}}>{t('plan.wbNamePending')}</Text>
  );
  return (
    <View style={{gap: 6, padding: 12, backgroundColor: colors.surface2, borderRadius: 8}}>
      {missing ? (
        <Text style={{fontSize: 11.5, color: colors.muted}}>{t('plan.wbTaskGone')}</Text>
      ) : null}
      {row(
        t('plan.wbSumProject'),
        h.projectName ? (
          <Text style={{fontSize: 12.5, color: colors.text}}>{h.projectName}</Text>
        ) : (
          pending
        ),
      )}
      {row(
        t('plan.wbSumGoal'),
        h.goalTitle ? (
          <Text style={{fontSize: 12.5, color: colors.text}}>{h.goalTitle}</Text>
        ) : (
          pending
        ),
      )}
      {row(
        t('plan.wbSumTask'),
        <View style={{gap: 2}}>
          <Text style={{fontSize: 12.5, fontWeight: '600', color: colors.text}}>
            {task.title || task.id} · {kind}
          </Text>
          {task.issue ? (
            <Pressable
              accessibilityRole="link"
              onPress={() => Linking.openURL(workbenchIssueLink(task.issue!)).catch(() => {})}
            >
              <Text style={{color: colors.brand, fontSize: 12}}>
                {task.issue.repository}#{task.issue.number}
              </Text>
            </Pressable>
          ) : null}
        </View>,
      )}
      {due
        ? row(t('plan.wbSumDue'), <Text style={{fontSize: 12.5, color: colors.text}}>{due}</Text>)
        : null}
      {task.criteria
        ? row(
            t('plan.workbenchCriteria'),
            <Text selectable style={{fontSize: 12.5, color: colors.text2}}>
              {task.criteria}
            </Text>,
          )
        : null}
    </View>
  );
}
