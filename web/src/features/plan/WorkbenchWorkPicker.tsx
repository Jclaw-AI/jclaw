import React, {useState} from 'react';
import {Linking, Pressable, Text, TextInput, View} from 'react-native';
import {useQuery} from '@tanstack/react-query';
import {colors, radii} from '../../theme/tokens';
import {useI18n} from '../../i18n';
import {getWorkbenchGoals, getWorkbenchTasks} from '../../shared/api/endpoints';
import {WorkbenchGoal, adaptWorkbenchGoal} from '../../data/workbenchGoal';
import {
  WorkbenchTask,
  adaptWorkbenchTask,
  workbenchDay,
  workbenchIssueLink,
  workbenchTaskMissing,
} from '../../data/workbenchTask';
import {
  DirGoal,
  RecentWork,
  WorkSelection,
  buildWorkDirectory,
  directoryIsEmpty,
  directoryState,
  filterWorkDirectory,
  onlyProject,
  recentWork,
  resolveSelection,
  sameSelection,
  selectionSummary,
} from '../../data/workbenchDirectory';
function Row({k, children}: {k: string; children: React.ReactNode}) {
  return (
    <View style={{flexDirection: 'row', gap: 8}}>
      <Text style={{width: 64, fontSize: 12, color: colors.muted}}>{k}</Text>
      <View style={{flex: 1, minWidth: 0}}>{children}</View>
    </View>
  );
}
export function WorkSelectionSummary({
  sel,
  goals,
  savedGoal,
  missing,
  onChange,
  locked,
  lockedReason,
}: {
  sel: WorkSelection;
  goals: WorkbenchGoal[];
  savedGoal?: WorkbenchGoal | null;
  missing?: boolean;
  onChange?: () => void;
  locked?: boolean;
  lockedReason?: string;
}) {
  const {t} = useI18n();
  const s = selectionSummary(sel, goals, savedGoal);
  const pending = (
    <Text style={{fontSize: 12.5, color: colors.muted}}>{t('plan.wbNamePending')}</Text>
  );
  const task = sel?.kind === 'task' ? sel.task : null;
  const criteria = task ? task.criteria : sel?.kind === 'goal' ? sel.goal.criteria : '';
  return (
    <View style={{gap: 6, padding: 12, backgroundColor: colors.surface2, borderRadius: 8}}>
      {missing ? (
        <Text style={{fontSize: 11.5, color: colors.muted}}>{t('plan.wbTaskGone')}</Text>
      ) : null}
      {!s ? (
        <Text style={{fontSize: 12.5, color: colors.text2}}>{t('plan.wwNone')}</Text>
      ) : (
        <>
          <Row k={t('plan.wbSumProject')}>
            {s.projectName ? (
              <Text style={{fontSize: 12.5, color: colors.text}}>{s.projectName}</Text>
            ) : (
              pending
            )}
          </Row>
          <Row k={t('plan.wbSumGoal')}>
            {s.goalTitle ? (
              <Text style={{fontSize: 12.5, color: colors.text}}>{s.goalTitle}</Text>
            ) : (
              pending
            )}
          </Row>
          <Row k={t('plan.wwSumWork')}>
            <Text style={{fontSize: 12.5, fontWeight: '600', color: colors.text}}>
              {s.selfBuilt ? t('plan.wwSelfBuilt') : s.taskTitle}
            </Text>
            {task?.issue ? (
              <Pressable
                accessibilityRole="link"
                onPress={() => Linking.openURL(workbenchIssueLink(task.issue!)).catch(() => {})}
              >
                <Text style={{color: colors.brand, fontSize: 12}}>
                  {task.issue.repository}#{task.issue.number}
                </Text>
              </Pressable>
            ) : null}
          </Row>
          {workbenchDay(s.dueAt) ? (
            <Row k={s.selfBuilt ? t('plan.wwGoalDue') : t('plan.wbSumDue')}>
              <Text style={{fontSize: 12.5, color: colors.text}}>{workbenchDay(s.dueAt)}</Text>
            </Row>
          ) : null}
          {criteria ? (
            <Row k={t('plan.workbenchCriteria')}>
              <Text selectable style={{fontSize: 12.5, color: colors.text2}}>
                {criteria}
              </Text>
            </Row>
          ) : null}
        </>
      )}
      {locked ? (
        <Text style={{fontSize: 11.5, color: colors.muted}}>
          {lockedReason || t('plan.wbTaskLocked')}
        </Text>
      ) : null}
      {onChange && !locked ? (
        <Pressable accessibilityRole="button" onPress={onChange} style={{alignSelf: 'flex-start'}}>
          <Text style={{fontSize: 12.5, fontWeight: '600', color: colors.brand}}>
            {sel ? t('plan.wwChange') : t('plan.wwChoose')}
          </Text>
        </Pressable>
      ) : null}
    </View>
  );
}
function Radio({on}: {on: boolean}) {
  return (
    <View
      style={{
        width: 16,
        height: 16,
        borderRadius: 8,
        borderWidth: 1.5,
        borderColor: on ? colors.brand : colors.muted,
        alignItems: 'center',
        justifyContent: 'center',
        marginTop: 1,
      }}
    >
      {on ? (
        <View style={{width: 8, height: 8, borderRadius: 4, backgroundColor: colors.brand}} />
      ) : null}
    </View>
  );
}
function PickRow({
  on,
  tag,
  title,
  meta,
  indent,
  onPress,
}: {
  on: boolean;
  tag: string;
  title: string;
  meta?: string;
  indent?: boolean;
  onPress: () => void;
}) {
  return (
    <Pressable
      accessibilityRole="radio"
      accessibilityState={{checked: on}}
      onPress={onPress}
      style={{
        flexDirection: 'row',
        gap: 8,
        alignItems: 'flex-start',
        paddingVertical: 7,
        paddingHorizontal: 8,
        marginLeft: indent ? 22 : 0,
        borderRadius: 8,
        backgroundColor: on ? colors.brandSoft : 'transparent',
      }}
    >
      <Radio on={on} />
      <View style={{flex: 1, minWidth: 0, gap: 2}}>
        <Text style={{fontSize: 12.5, color: colors.text, fontWeight: indent ? '400' : '600'}}>
          {tag ? (
            <Text style={{fontSize: 11, color: colors.muted, fontWeight: '400'}}>{tag} </Text>
          ) : null}
          {title}
        </Text>
        {meta ? <Text style={{fontSize: 11.5, color: colors.muted}}>{meta}</Text> : null}
      </View>
    </Pressable>
  );
}
function taskMeta(task: WorkbenchTask, t: (k: string) => string): string {
  const due = workbenchDay(task.due_at);
  return [
    due ? `${t('plan.wbSumDue')} ${due.slice(5)}` : '',
    task.kind === 'development' ? t('plan.wbKindDev') : t('plan.wbKindNonCode'),
    task.issue ? `${task.issue.repository}#${task.issue.number}` : '',
  ]
    .filter(Boolean)
    .join(' · ');
}
function GoalBlock({
  g,
  value,
  onPick,
  tasksFailed,
}: {
  g: DirGoal;
  value: WorkSelection;
  onPick: (sel: WorkSelection) => void;
  tasksFailed: boolean;
}) {
  const {t} = useI18n();
  const due = workbenchDay(g.goal.due_at);
  const meta = [
    due ? `${t('plan.wwGoalDue')} ${due}` : '',
    !g.tasks.length && !tasksFailed ? t('plan.wwGoalNoTasks') : '',
  ]
    .filter(Boolean)
    .join(' · ');
  return (
    <View>
      <PickRow
        on={sameSelection(value, {kind: 'goal', goal: g.goal})}
        tag={t('plan.wwGoal')}
        title={g.goal.title || t('plan.wbNamePending')}
        meta={meta}
        onPress={() => onPick({kind: 'goal', goal: g.goal})}
      />
      {g.tasks.map((task) => (
        <PickRow
          key={task.id}
          indent
          on={sameSelection(value, {kind: 'task', task})}
          tag={t('plan.wwTask')}
          title={task.title || task.id}
          meta={taskMeta(task, t)}
          onPress={() => onPick({kind: 'task', task})}
        />
      ))}
    </View>
  );
}
function useWorkDirectory(targetUser?: string) {
  const who = targetUser || 'self';
  const goalsQ = useQuery({
    queryKey: ['workbench-goals', who],
    queryFn: () => getWorkbenchGoals(targetUser),
    staleTime: 0,
    retry: false,
  });
  const tasksQ = useQuery({
    queryKey: ['workbench-tasks', who],
    queryFn: () => getWorkbenchTasks(targetUser),
    staleTime: 0,
    retry: false,
  });
  const goals = (goalsQ.data?.goals || [])
    .map(adaptWorkbenchGoal)
    .filter((g): g is WorkbenchGoal => !!g);
  const tasks = (tasksQ.data?.tasks || [])
    .map(adaptWorkbenchTask)
    .filter((x): x is WorkbenchTask => !!x);
  const dir = buildWorkDirectory(goals, tasks);
  const {state, tasksFailed} = directoryState(goalsQ, tasksQ, dir);
  const disabled = !!goalsQ.data && !goalsQ.data.enabled && !!tasksQ.data && !tasksQ.data.enabled;
  return {
    goalsQ,
    tasksQ,
    goals,
    tasks,
    dir,
    state,
    tasksFailed,
    disabled,
    fetching: goalsQ.isFetching || tasksQ.isFetching,
    refetch: () => {
      void goalsQ.refetch();
      void tasksQ.refetch();
    },
  };
}
type WorkDir = ReturnType<typeof useWorkDirectory>;
function Chip({on, label, onPress}: {on: boolean; label: string; onPress: () => void}) {
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityState={{selected: on}}
      onPress={onPress}
      style={{
        paddingHorizontal: 10,
        paddingVertical: 4,
        borderRadius: radii.pill,
        borderWidth: 1,
        borderColor: on ? colors.brand : colors.border,
        backgroundColor: on ? colors.brandSoft : 'transparent',
        maxWidth: '100%',
      }}
    >
      <Text numberOfLines={1} style={{fontSize: 12, color: on ? colors.brand : colors.text2}}>
        {label}
      </Text>
    </Pressable>
  );
}
function WorkDirectoryList({
  d,
  value,
  onPick,
  showNone,
}: {
  d: WorkDir;
  value: WorkSelection;
  onPick: (sel: WorkSelection) => void;
  showNone: boolean;
}) {
  const {t} = useI18n();
  const [query, setQuery] = useState('');
  const [project, setProject] = useState('');
  const {state, tasksFailed, fetching, refetch} = d;
  const shown = onlyProject(filterWorkDirectory(d.dir, query), project);
  const link = (text: string, onPress: () => void, disabled?: boolean) => (
    <Pressable accessibilityRole="button" disabled={disabled} onPress={onPress} hitSlop={6}>
      <Text
        style={{fontSize: 12.5, fontWeight: '600', color: disabled ? colors.muted : colors.brand}}
      >
        {text}
      </Text>
    </Pressable>
  );
  return (
    <View style={{gap: 6}}>
      <TextInput
        value={query}
        onChangeText={setQuery}
        placeholder={t('plan.wwSearchPh')}
        placeholderTextColor={colors.muted}
        accessibilityLabel={t('plan.wwSearchPh')}
        style={{
          borderWidth: 1,
          borderColor: colors.border,
          borderRadius: radii.control,
          paddingHorizontal: 10,
          paddingVertical: 6,
          fontSize: 12.5,
          color: colors.text,
        }}
      />
      {d.dir.projects.length > 1 ? (
        <View style={{flexDirection: 'row', flexWrap: 'wrap', gap: 6}}>
          <Chip on={!project} label={t('plan.wwAllProjects')} onPress={() => setProject('')} />
          {d.dir.projects.map((p) => (
            <Chip
              key={p.project_id}
              on={project === p.project_id}
              label={p.project_name || t('plan.wbNamePending')}
              onPress={() => setProject(project === p.project_id ? '' : p.project_id)}
            />
          ))}
        </View>
      ) : null}

      {showNone ? (
        <PickRow on={!value} tag="" title={t('plan.wwNone')} onPress={() => onPick(null)} />
      ) : null}

      {state === 'loading' ? (
        <Text style={{fontSize: 12, color: colors.muted}}>{t('plan.wwLoading')}</Text>
      ) : null}
      {state === 'error' ? (
        <View style={{flexDirection: 'row', gap: 10, alignItems: 'center', flexWrap: 'wrap'}}>
          <Text style={{fontSize: 12, color: colors.red}}>
            {t('plan.wwLoadFailed')}
            {d.goalsQ.data?.message ? `：${d.goalsQ.data.message}` : ''}
          </Text>
          {link(t('plan.wwRetry'), refetch, fetching)}
        </View>
      ) : null}
      {state === 'no_goals' ? (
        <Text style={{fontSize: 12, color: colors.text2}}>{t('plan.wwNoGoals')}</Text>
      ) : null}

      {d.goalsQ.data?.scope === 'department' && state === 'ready' ? (
        <Text style={{fontSize: 11.5, color: colors.muted}}>{t('plan.wwScopeDepartment')}</Text>
      ) : null}
      {state === 'ready' && tasksFailed ? (
        <View style={{flexDirection: 'row', gap: 10, alignItems: 'center', flexWrap: 'wrap'}}>
          <Text style={{fontSize: 12, color: colors.red}}>{t('plan.wwTasksFailed')}</Text>
          {link(t('plan.wwRetry'), refetch, fetching)}
        </View>
      ) : null}
      {state === 'ready' && (query.trim() || project) && directoryIsEmpty(shown) ? (
        <Text style={{fontSize: 12, color: colors.muted}}>
          {t('plan.wwNoMatch', {q: query.trim()})}
        </Text>
      ) : null}
      {state === 'ready' && !directoryIsEmpty(shown) ? (
        <Text style={{fontSize: 11.5, color: colors.muted}}>{t('plan.wwHelp')}</Text>
      ) : null}

      {shown.projects.map((p) => (
        <View key={p.project_id} style={{gap: 2}}>
          <Text style={{fontSize: 12, fontWeight: '700', color: colors.text2, marginTop: 4}}>
            {p.project_name || t('plan.wbNamePending')}
          </Text>
          {p.goals.map((g) => (
            <GoalBlock key={g.key} g={g} value={value} onPick={onPick} tasksFailed={tasksFailed} />
          ))}
        </View>
      ))}
      {shown.orphans.length ? (
        <View style={{gap: 2}}>
          <Text style={{fontSize: 12, fontWeight: '700', color: colors.muted, marginTop: 4}}>
            {t('plan.wwOrphans')}
          </Text>
          {shown.orphans.map((task) => (
            <PickRow
              key={task.id}
              indent
              on={sameSelection(value, {kind: 'task', task})}
              tag={t('plan.wwTask')}
              title={task.title || task.id}
              meta={taskMeta(task, t)}
              onPress={() => onPick({kind: 'task', task})}
            />
          ))}
        </View>
      ) : null}
    </View>
  );
}
function crumb(
  sel: WorkSelection,
  goals: WorkbenchGoal[],
  savedGoal: WorkbenchGoal | null | undefined,
  t: (k: string) => string,
): string {
  const s = selectionSummary(sel, goals, savedGoal);
  if (!s) return t('plan.wwNone');
  const pending = t('plan.wbNamePending');
  return [
    s.projectName || pending,
    s.goalTitle || pending,
    s.selfBuilt ? t('plan.wwSelfBuiltShort') : s.taskTitle,
  ].join(' › ');
}
export function WorkbenchWorkPicker({
  targetUser,
  value,
  onChange,
  locked,
  lockedReason,
  savedGoal,
  recentFrom,
}: {
  targetUser?: string;
  value: WorkSelection;
  onChange: (
    sel: WorkSelection,
    opts?: {
      continuesWorkOf?: string;
    },
  ) => void;
  locked?: boolean;
  lockedReason?: string;
  savedGoal?: WorkbenchGoal | null;
  recentFrom?: Array<{
    id?: string;
    plan_date?: string;
    workbench_task?: WorkbenchTask | null;
    workbench_goal?: WorkbenchGoal | null;
  }> | null;
}) {
  const {t} = useI18n();
  const d = useWorkDirectory(targetUser);
  const [open, setOpen] = useState(false);
  if (d.disabled && !value) return null;
  const missing =
    value?.kind === 'task' &&
    workbenchTaskMissing(
      value.task,
      d.tasksQ.data ? {available: d.tasksQ.data.available, tasks: d.tasks} : null,
    );
  const pick = (sel: WorkSelection) => {
    onChange(sel);
    setOpen(false);
  };
  const recent = locked
    ? []
    : recentWork(recentFrom, d.dir).filter((r) => !sameSelection(r, value));
  const pickRecent = (r: RecentWork) => {
    const {fromItemId, ...sel} = r;
    onChange(sel as WorkSelection, fromItemId ? {continuesWorkOf: fromItemId} : undefined);
    setOpen(false);
  };
  const shownSel = resolveSelection(value, d.dir);
  const s = selectionSummary(shownSel, d.goals, savedGoal);
  const detail =
    shownSel?.kind === 'task'
      ? taskMeta(shownSel.task, t)
      : s && workbenchDay(s.dueAt)
        ? `${t('plan.wwGoalDue')} ${workbenchDay(s.dueAt)}`
        : '';
  return (
    <View style={{gap: 6}}>
      <Text style={{fontWeight: '600', fontSize: 13, color: colors.text}}>
        {t('plan.wwLabelOptional')}
      </Text>

      <View
        style={{
          flexDirection: 'row',
          alignItems: 'center',
          gap: 8,
          padding: 10,
          borderRadius: 10,
          borderWidth: 1,
          borderColor: open ? colors.brand : colors.border,
          backgroundColor: value ? colors.brandSoft : colors.surface,
        }}
      >
        <Pressable
          accessibilityRole="button"
          accessibilityState={{expanded: open}}
          disabled={locked}
          onPress={() => setOpen((o) => !o)}
          style={{flex: 1, minWidth: 0, gap: 2}}
        >
          <Text
            style={{
              fontSize: 12.5,
              color: value ? colors.text : colors.text2,
              fontWeight: value ? '600' : '400',
            }}
          >
            {crumb(shownSel, d.goals, savedGoal, t)}
          </Text>
          {detail ? <Text style={{fontSize: 11.5, color: colors.muted}}>{detail}</Text> : null}
        </Pressable>
        {value && !locked ? (
          <Pressable
            accessibilityRole="button"
            accessibilityLabel={t('plan.wwClear')}
            hitSlop={8}
            onPress={() => pick(null)}
          >
            <Text style={{fontSize: 13, color: colors.muted}}>✕</Text>
          </Pressable>
        ) : null}
        {!locked ? (
          <Pressable accessibilityRole="button" hitSlop={6} onPress={() => setOpen((o) => !o)}>
            <Text style={{fontSize: 12.5, fontWeight: '600', color: colors.brand}}>
              {open ? t('plan.wwCollapse') : value ? t('plan.wwChange') : t('plan.wwChoose')}
            </Text>
          </Pressable>
        ) : null}
      </View>
      {missing ? (
        <Text style={{fontSize: 11.5, color: colors.muted}}>{t('plan.wbTaskGone')}</Text>
      ) : null}
      {locked ? (
        <Text style={{fontSize: 11.5, color: colors.muted}}>
          {lockedReason || t('plan.wbTaskLocked')}
        </Text>
      ) : null}
      {shownSel?.kind === 'task' && shownSel.task.criteria ? (
        <Text selectable style={{fontSize: 11.5, color: colors.text2}}>
          {t('plan.workbenchCriteria')}：{shownSel.task.criteria}
        </Text>
      ) : null}

      {!open && recent.length ? (
        <View style={{flexDirection: 'row', flexWrap: 'wrap', gap: 6, alignItems: 'center'}}>
          <Text style={{fontSize: 11.5, color: colors.muted}}>{t('plan.wwRecent')}</Text>
          {recent.map((r) => (
            <Chip
              key={
                r.kind === 'task'
                  ? 't:' + r.task.id
                  : 'g:' + r.goal.project_id + '/' + r.goal.cycle_id
              }
              on={false}
              label={
                r.kind === 'task'
                  ? r.task.title || r.task.id
                  : `${r.goal.title}${t('plan.wwSelfBuiltShort')}`
              }
              onPress={() => pickRecent(r)}
            />
          ))}
        </View>
      ) : null}

      {open ? (
        <View
          style={{
            gap: 6,
            padding: 10,
            borderRadius: 10,
            borderWidth: 1,
            borderColor: colors.border,
          }}
        >
          {d.fetching && d.state === 'ready' ? (
            <Text style={{fontSize: 11.5, color: colors.muted}}>{t('plan.wwUpdating')}</Text>
          ) : null}
          <WorkDirectoryList d={d} value={value} onPick={pick} showNone />
        </View>
      ) : null}
    </View>
  );
}
export function WorkDirectoryPanel({
  onPlan,
}: {
  onPlan: (sel: Exclude<WorkSelection, null>) => void;
}) {
  const {t} = useI18n();
  const d = useWorkDirectory();
  const [open, setOpen] = useState(false);
  if (d.disabled) return null;
  const goalCount = d.dir.projects.reduce((n, p) => n + p.goals.length, 0);
  const counts =
    d.state === 'ready' ? t('plan.wwPanelCount', {goals: goalCount, tasks: d.tasks.length}) : '';
  return (
    <View
      style={{
        gap: 8,
        padding: 12,
        borderRadius: 10,
        borderWidth: 1,
        borderColor: colors.border,
        backgroundColor: colors.surface,
      }}
    >
      <Pressable
        accessibilityRole="button"
        accessibilityState={{expanded: open}}
        onPress={() => setOpen((o) => !o)}
        style={{flexDirection: 'row', alignItems: 'center', gap: 8, flexWrap: 'wrap'}}
      >
        <Text style={{fontSize: 13.5, fontWeight: '700', color: colors.text}}>
          {open ? '▾' : '▸'} {t('plan.wwLabel')}
        </Text>
        {counts ? <Text style={{fontSize: 12, color: colors.muted}}>{counts}</Text> : null}
        {d.fetching && d.state === 'ready' ? (
          <Text style={{fontSize: 11.5, color: colors.muted}}>{t('plan.wwUpdating')}</Text>
        ) : null}
      </Pressable>
      {open ? (
        <>
          <Text style={{fontSize: 11.5, color: colors.muted}}>{t('plan.wwPanelHelp')}</Text>
          <WorkDirectoryList
            d={d}
            value={null}
            onPick={(sel) => {
              if (sel) onPlan(sel);
            }}
            showNone={false}
          />
        </>
      ) : null}
    </View>
  );
}
