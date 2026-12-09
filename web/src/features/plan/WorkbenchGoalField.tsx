import React from 'react';
import {Pressable, Text, View} from 'react-native';
import {openExternalUrl} from '../../shared/openExternalUrl';
import {colors} from '../../theme/tokens';
import {useI18n} from '../../i18n';
import {WorkbenchGoal, workbenchGoalLink} from '../../data/workbenchGoal';
export function WorkbenchGoalSummary({goal}: {goal?: WorkbenchGoal | null}) {
  const {t} = useI18n();
  if (!goal) return null;
  const link = workbenchGoalLink(goal);
  return (
    <View style={{gap: 6, padding: 12, backgroundColor: colors.surface2, borderRadius: 8}}>
      <Text style={{fontWeight: '600', color: colors.text}}>
        {goal.project_name} · {goal.title}
      </Text>
      {goal.goal ? (
        <Text selectable style={{color: colors.text2}}>
          {goal.goal}
        </Text>
      ) : null}
      {goal.due_at ? (
        <Text style={{color: colors.text2}}>
          {t('plan.workbenchDue')}：{goal.due_at}
        </Text>
      ) : null}
      {goal.criteria ? (
        <Text selectable style={{color: colors.text2}}>
          {t('plan.workbenchCriteria')}：{goal.criteria}
        </Text>
      ) : null}
      <Text style={{fontSize: 11, color: colors.muted}}>{t('plan.workbenchHistory')}</Text>
      {link ? (
        <Pressable accessibilityRole="link" onPress={() => openExternalUrl(link)}>
          <Text style={{color: colors.brand}}>{t('plan.workbenchOpen')}</Text>
        </Pressable>
      ) : null}
    </View>
  );
}
export function WorkbenchGoalOnlyNote({goal}: {goal?: WorkbenchGoal | null}) {
  const {t} = useI18n();
  if (!goal) return null;
  return (
    <View style={{gap: 6}}>
      <Text style={{fontSize: 12, color: colors.muted}}>{t('plan.wbGoalOnly')}</Text>
      <WorkbenchGoalSummary goal={goal} />
    </View>
  );
}
