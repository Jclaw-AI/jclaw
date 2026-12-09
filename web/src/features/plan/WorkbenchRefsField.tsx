import React, {useEffect, useState} from 'react';
import {Pressable, Text, TextInput, View} from 'react-native';
import {openExternalUrl} from '../../shared/openExternalUrl';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {colors, radii} from '../../theme/tokens';
import {useI18n} from '../../i18n';
import {
  getWorkbenchCandidates,
  getWorkbenchDailyId,
  patchPlanItem,
} from '../../shared/api/endpoints';
import {todayYmdJst} from '../../data/plan';
import {RecentCommitsPicker} from './RecentCommitsPicker';
import {
  DraftEv,
  DraftIssue,
  EVIDENCE_KINDS,
  RefsError,
  WorkbenchCandidate,
  WorkbenchEvidence,
  WorkbenchRefs,
  activityView,
  adaptCandidatesFeed,
  applyPastedLink,
  candidatesView,
  draftToRefs,
  mergeCandidates,
  refsAfterPatch,
  validateWorkbenchRefs,
  workbenchEvidenceLink,
  workbenchIssueLink,
  WorkbenchIssueRef,
} from '../../data/workbenchTask';
export function WorkbenchRefsList({refs}: {refs?: WorkbenchRefs | null}) {
  const {t} = useI18n();
  if (!refs || (!refs.issue_refs.length && !refs.evidence.length)) return null;
  const line = (label: string, link: string | undefined, key: string) =>
    link ? (
      <Pressable key={key} accessibilityRole="link" onPress={() => openExternalUrl(link)}>
        <Text style={{color: colors.brand, fontSize: 12}}>{label}</Text>
      </Pressable>
    ) : (
      <Text key={key} style={{color: colors.text2, fontSize: 12}}>
        {label}
      </Text>
    );
  return (
    <View style={{gap: 4}}>
      {refs.issue_refs.map((r, i) =>
        line(`Issue ${r.repository}#${r.number}`, workbenchIssueLink(r), `i${i}`),
      )}
      {refs.evidence.map((e, i) => line(evidenceText(e, t), workbenchEvidenceLink(e), `e${i}`))}
    </View>
  );
}
function evidenceText(e: WorkbenchEvidence, t: (k: string) => string): string {
  const kind = t(`plan.wbEv.${e.kind}`);
  if (e.kind === 'document') return `${kind} · ${e.title}`;
  if (e.kind === 'commit') return `${kind} · ${e.repository}@${e.sha.slice(0, 7)}`;
  return `${kind} · ${e.repository}#${e.number}`;
}
const toDraft = (refs: WorkbenchRefs | null | undefined) => ({
  issues: (refs?.issue_refs || []).map((r) => ({
    repository: r.repository,
    number: String(r.number),
  })),
  evidence: (refs?.evidence || []).map((e): DraftEv => ({
    kind: e.kind,
    repository: 'repository' in e ? e.repository : '',
    number: 'number' in e ? String(e.number) : '',
    sha: e.kind === 'commit' ? e.sha : '',
    title: e.kind === 'document' ? e.title : '',
    url: e.kind === 'document' ? e.url : '',
  })),
});
export function WorkbenchRefsField({
  itemId,
  initial,
  onSaved,
  focusKey,
  taskIssue,
  targetUser,
}: {
  itemId: string;
  initial?: WorkbenchRefs | null;
  onSaved?: () => void;
  taskIssue?: WorkbenchIssueRef | null;
  focusKey?: number;
  targetUser?: string;
}) {
  const {t} = useI18n();
  const qc = useQueryClient();
  const [shown, setShown] = useState<WorkbenchRefs | null>(initial ?? null);
  const [open, setOpen] = useState(false);
  const [issues, setIssues] = useState<DraftIssue[]>([]);
  const [evidence, setEvidence] = useState<DraftEv[]>([]);
  const [errs, setErrs] = useState<RefsError[]>([]);
  const [serverErr, setServerErr] = useState('');
  const [saving, setSaving] = useState(false);
  const [paste, setPaste] = useState('');
  const [pasteNote, setPasteNote] = useState<'' | 'added' | 'dup' | 'task_issue' | 'bad'>('');
  useEffect(() => {
    setShown(initial ?? null);
  }, [initial]);
  function openEditor() {
    const d = toDraft(shown);
    setIssues(d.issues);
    setEvidence(d.evidence);
    setErrs([]);
    setServerErr('');
    setPasteNote('');
    setOpen(true);
  }
  useEffect(() => {
    if (focusKey) openEditor();
  }, [focusKey]);
  function takePaste(text: string) {
    if (!text.trim()) return;
    const base = open ? {issues, evidence} : toDraft(shown);
    const r = applyPastedLink(base, text, taskIssue);
    setPasteNote(r.notice);
    if (r.notice === 'bad') return;
    setPaste('');
    if (r.notice !== 'added') return;
    setIssues(r.issues);
    setEvidence(r.evidence);
    setErrs([]);
    setServerErr('');
    setOpen(true);
  }
  const bad = (at: 'issue' | 'evidence', index: number) =>
    errs.some((e) => 'index' in e && e.at === at && e.index === index);
  const errText = (e: RefsError) => t(`plan.wbErr.${e.reason}`);
  async function patchRefs(refs: WorkbenchRefs | null): Promise<boolean> {
    setServerErr('');
    setSaving(true);
    try {
      const r = await patchPlanItem(itemId, {workbench_refs: refs});
      if (
        r &&
        (
          r as {
            error?: string;
          }
        ).error
      )
        throw new Error(
          String(
            (
              r as {
                error?: string;
              }
            ).error,
          ),
        );
      setShown(refsAfterPatch(r, refs));
      void qc.invalidateQueries({queryKey: ['plan-week']});
      void qc.invalidateQueries({queryKey: ['tasks']});
      void qc.invalidateQueries({queryKey: ['workbench-feedback']});
      void qc.invalidateQueries({queryKey: ['workbench-candidates']});
      onSaved?.();
      return true;
    } catch (e) {
      setServerErr(`${(e as Error)?.message || t('plan.errSubmit')} ${t('plan.wbNotSaved')}`);
      return false;
    } finally {
      setSaving(false);
    }
  }
  async function save(clear = false) {
    const refs = clear ? null : draftToRefs(issues, evidence);
    if (refs) {
      const found = validateWorkbenchRefs(refs);
      setErrs(found);
      if (found.length) return;
    }
    if (await patchRefs(refs)) {
      setOpen(false);
      setPasteNote('');
    }
  }
  const input = (
    value: string,
    onChange: (v: string) => void,
    placeholder: string,
    invalid: boolean,
    flex = 1,
  ) => (
    <TextInput
      value={value}
      onChangeText={onChange}
      placeholder={placeholder}
      autoCapitalize="none"
      autoCorrect={false}
      style={{
        flex,
        minWidth: 0,
        borderWidth: 1,
        borderColor: invalid ? colors.red : colors.border,
        borderRadius: radii.control,
        paddingHorizontal: 8,
        paddingVertical: 6,
        fontSize: 12,
        color: colors.text,
      }}
    />
  );
  const noteText =
    pasteNote === 'bad'
      ? t('plan.wbPasteBad')
      : pasteNote === 'dup'
        ? t('plan.wbPasteDup')
        : pasteNote === 'added'
          ? t('plan.wbPasteAdded')
          : pasteNote === 'task_issue' && taskIssue
            ? t('plan.wbRefsIssueAuto', {ref: `${taskIssue.repository}#${taskIssue.number}`})
            : '';
  return (
    <View style={{gap: 8}}>
      <View style={{flexDirection: 'row', alignItems: 'center', justifyContent: 'space-between'}}>
        <Text style={{fontWeight: '600', fontSize: 13, color: colors.text}}>
          {t('plan.wbRefsLabel')}
        </Text>
        {!open ? (
          <Pressable onPress={openEditor}>
            <Text style={{color: colors.brand, fontSize: 12}}>{t('plan.wbRefsEdit')}</Text>
          </Pressable>
        ) : null}
      </View>

      <View style={{gap: 4}}>
        <TextInput
          value={paste}
          accessibilityLabel={t('plan.wbPasteLabel')}
          placeholder={t('plan.wbPastePh')}
          autoCapitalize="none"
          autoCorrect={false}
          onSubmitEditing={() => takePaste(paste)}
          onChangeText={(v) => {
            const pasted = v.length - paste.length >= 8 && /^\s*https?:\/\//i.test(v);
            setPaste(v);
            if (pasteNote) setPasteNote('');
            if (pasted) takePaste(v);
          }}
          style={{
            borderWidth: 1,
            borderColor: pasteNote === 'bad' ? colors.red : colors.border,
            borderRadius: radii.control,
            paddingHorizontal: 8,
            paddingVertical: 6,
            fontSize: 12,
            color: colors.text,
          }}
        />
        {noteText ? (
          <Text style={{fontSize: 12, color: pasteNote === 'bad' ? colors.red : colors.muted}}>
            {noteText}
          </Text>
        ) : null}
      </View>
      <WorkbenchCandidatesPanel
        itemId={itemId}
        targetUser={targetUser}
        refs={shown}
        saving={saving}
        onAdd={(refs) => patchRefs(refs)}
      />
      {!open ? (
        <WorkbenchRefsList refs={shown} />
      ) : (
        <View style={{gap: 8}}>
          <Text style={{fontSize: 12, color: colors.text2}}>{t('plan.wbRefsIssues')}</Text>
          {taskIssue ? (
            <Text style={{fontSize: 12, color: colors.muted}}>
              {t('plan.wbRefsIssueAuto', {ref: `${taskIssue.repository}#${taskIssue.number}`})}
            </Text>
          ) : null}
          {issues.map((r, i) => (
            <View key={`i${i}`} style={{flexDirection: 'row', gap: 6, alignItems: 'center'}}>
              {input(
                r.repository,
                (v) => setIssues((a) => a.map((x, j) => (j === i ? {...x, repository: v} : x))),
                t('plan.wbPhRepo'),
                bad('issue', i),
                2,
              )}
              {input(
                r.number,
                (v) => setIssues((a) => a.map((x, j) => (j === i ? {...x, number: v} : x))),
                '#',
                bad('issue', i),
              )}
              <Pressable onPress={() => setIssues((a) => a.filter((_, j) => j !== i))}>
                <Text style={{color: colors.muted}}>×</Text>
              </Pressable>
            </View>
          ))}
          <Pressable onPress={() => setIssues((a) => [...a, {repository: '', number: ''}])}>
            <Text style={{color: colors.brand, fontSize: 12}}>+ {t('plan.wbAddIssue')}</Text>
          </Pressable>

          <Text style={{fontSize: 12, color: colors.text2}}>{t('plan.wbRefsEvidence')}</Text>
          {evidence.map((e, i) => (
            <View key={`e${i}`} style={{gap: 4}}>
              <View style={{flexDirection: 'row', gap: 4, flexWrap: 'wrap'}}>
                {EVIDENCE_KINDS.map((k) => (
                  <Pressable
                    key={k}
                    onPress={() =>
                      setEvidence((a) => a.map((x, j) => (j === i ? {...x, kind: k} : x)))
                    }
                    style={{
                      paddingHorizontal: 8,
                      paddingVertical: 3,
                      borderRadius: 999,
                      borderWidth: 1,
                      borderColor: e.kind === k ? colors.brand : colors.border,
                    }}
                  >
                    <Text style={{fontSize: 11, color: e.kind === k ? colors.brand : colors.text2}}>
                      {t(`plan.wbEv.${k}`)}
                    </Text>
                  </Pressable>
                ))}
                <Pressable onPress={() => setEvidence((a) => a.filter((_, j) => j !== i))}>
                  <Text style={{color: colors.muted}}>×</Text>
                </Pressable>
              </View>
              <View style={{flexDirection: 'row', gap: 6}}>
                {e.kind === 'document' ? (
                  <>
                    {input(
                      e.title,
                      (v) => setEvidence((a) => a.map((x, j) => (j === i ? {...x, title: v} : x))),
                      t('plan.wbPhTitle'),
                      bad('evidence', i),
                    )}
                    {input(
                      e.url,
                      (v) => setEvidence((a) => a.map((x, j) => (j === i ? {...x, url: v} : x))),
                      'https://',
                      bad('evidence', i),
                      2,
                    )}
                  </>
                ) : (
                  <>
                    {input(
                      e.repository,
                      (v) =>
                        setEvidence((a) => a.map((x, j) => (j === i ? {...x, repository: v} : x))),
                      t('plan.wbPhRepo'),
                      bad('evidence', i),
                      2,
                    )}
                    {e.kind === 'commit'
                      ? input(
                          e.sha,
                          (v) =>
                            setEvidence((a) => a.map((x, j) => (j === i ? {...x, sha: v} : x))),
                          t('plan.wbPhSha'),
                          bad('evidence', i),
                          3,
                        )
                      : input(
                          e.number,
                          (v) =>
                            setEvidence((a) => a.map((x, j) => (j === i ? {...x, number: v} : x))),
                          '#',
                          bad('evidence', i),
                        )}
                  </>
                )}
              </View>
            </View>
          ))}
          <Pressable
            onPress={() =>
              setEvidence((a) => [
                ...a,
                {kind: 'pr', repository: '', number: '', sha: '', title: '', url: ''},
              ])
            }
          >
            <Text style={{color: colors.brand, fontSize: 12}}>+ {t('plan.wbAddEvidence')}</Text>
          </Pressable>

          {errs.map((e, i) => (
            <Text key={`x${i}`} style={{color: colors.red, fontSize: 12}}>
              {'index' in e
                ? `${e.at === 'issue' ? 'Issue' : t('plan.wbRefsEvidence')} ${e.index + 1}: `
                : ''}
              {errText(e)}
            </Text>
          ))}
          {serverErr ? <Text style={{color: colors.red, fontSize: 12}}>{serverErr}</Text> : null}
          <View style={{flexDirection: 'row', gap: 12}}>
            <Pressable disabled={saving} onPress={() => void save()}>
              <Text style={{color: colors.brand, fontWeight: '600'}}>
                {saving ? t('detail.saving') : t('plan.save')}
              </Text>
            </Pressable>
            <Pressable disabled={saving} onPress={() => void save(true)}>
              <Text style={{color: colors.muted}}>{t('plan.wbRefsClear')}</Text>
            </Pressable>
            <Pressable disabled={saving} onPress={() => setOpen(false)}>
              <Text style={{color: colors.muted}}>{t('common.cancel')}</Text>
            </Pressable>
          </View>
        </View>
      )}
    </View>
  );
}
function WorkbenchCandidatesPanel({
  itemId,
  targetUser,
  refs,
  saving,
  onAdd,
}: {
  itemId: string;
  targetUser?: string;
  refs: WorkbenchRefs | null;
  saving: boolean;
  onAdd: (refs: WorkbenchRefs) => Promise<boolean>;
}) {
  const {t} = useI18n();
  const [open, setOpen] = useState(false);
  const query = useQuery({
    queryKey: ['workbench-candidates', targetUser || 'self', itemId],
    queryFn: async () => adaptCandidatesFeed(await getWorkbenchCandidates(targetUser, itemId)),
    enabled: !!itemId,
    staleTime: 60000,
    retry: false,
  });
  const dailyQuery = useQuery({
    queryKey: ['workbench-daily-id', itemId],
    queryFn: () => getWorkbenchDailyId(itemId),
    enabled: !!itemId,
    staleTime: 60000,
    retry: false,
  });
  const status = (
    query.error as {
      status?: number;
    } | null
  )?.status;
  const view = candidatesView(query.data, {status, failed: query.isError, refs});
  const activity = activityView(query.data, {status, failed: query.isError, refs});
  if (view.kind === 'hidden') return null;
  const box = {gap: 6, padding: 10, borderRadius: 8, borderWidth: 1, borderColor: colors.border};
  const muted = (text: string) => <Text style={{fontSize: 12, color: colors.muted}}>{text}</Text>;
  const facts =
    view.kind === 'unavailable' ? (
      <View style={box}>
        <PanelTitle text={t('plan.wbCandidatesLabel')} />
        <Text
          style={{fontSize: 12, color: view.failure === 'retryable' ? colors.red : colors.text2}}
        >
          {t('plan.wbCandFail.' + view.failure)}
        </Text>
        {view.message ? muted(view.message) : null}
        {view.retryable ? (
          <Pressable
            accessibilityRole="button"
            disabled={query.isFetching}
            onPress={() => void query.refetch()}
            style={{alignSelf: 'flex-start'}}
          >
            <Text
              style={{
                fontSize: 12,
                fontWeight: '600',
                color: query.isFetching ? colors.muted : colors.brand,
              }}
            >
              {t('plan.wbCandRetry')}
            </Text>
          </Pressable>
        ) : null}
      </View>
    ) : view.kind === 'empty' ? (
      <View style={box}>
        <PanelTitle text={t('plan.wbCandidatesLabel')} />
        {muted(t('plan.wbCandidatesEmpty'))}
      </View>
    ) : (
      <CandidateList
        title={t('plan.wbCandidatesLabel')}
        items={view.items}
        refs={refs}
        saving={saving}
        onAdd={onAdd}
      />
    );
  const feed = query.data;
  const recent =
    activity.kind === 'hidden' ? null : activity.kind === 'not_wired' ? (
      <View style={box}>
        <PanelTitle text={t('plan.wbActivityLabel')} />
        {muted(t('plan.wbActivityNotWired'))}
      </View>
    ) : activity.kind === 'empty' ? (
      <View style={box}>
        <PanelTitle text={t('plan.wbActivityLabel')} />
        {muted(t('plan.wbActivityEmpty'))}
      </View>
    ) : (
      <RecentCommitsPicker
        items={activity.items}
        refs={refs}
        saving={saving}
        onAdd={onAdd}
        workDate={dailyQuery.data?.work_date || ''}
        today={todayYmdJst()}
        truncated={feed?.activityTruncated}
        notice={feed?.candidateNotice}
        stale={feed?.stale}
        onRefresh={() => {
          void query.refetch();
          void dailyQuery.refetch();
        }}
      />
    );
  const factsCount = view.kind === 'items' ? view.items.length : null;
  const recentCount =
    activity.kind === 'items' ? activity.items.length : activity.kind === 'empty' ? 0 : null;
  const counts =
    factsCount != null && recentCount != null
      ? t('plan.wbPickFromGithubCount', {facts: factsCount, recent: recentCount})
      : '';
  return (
    <View style={{gap: 8}}>
      <Pressable
        onPress={() => setOpen((o) => !o)}
        accessibilityRole="button"
        accessibilityState={{expanded: open}}
        style={{flexDirection: 'row', alignItems: 'center', gap: 8, flexWrap: 'wrap'}}
      >
        <Text style={{fontSize: 12.5, fontWeight: '600', color: colors.brand}}>
          {open ? '▾' : '▸'} {t('plan.wbPickFromGithub')}
        </Text>
        {counts ? <Text style={{fontSize: 11.5, color: colors.muted}}>{counts}</Text> : null}
      </Pressable>
      {open ? (
        <>
          {facts}
          {recent}
        </>
      ) : null}
    </View>
  );
}
function PanelTitle({text}: {text: string}) {
  return <Text style={{fontWeight: '600', fontSize: 12.5, color: colors.text}}>{text}</Text>;
}
function CandidateList({
  title,
  items,
  refs,
  saving,
  onAdd,
  notes,
}: {
  title: string;
  items: {
    c: WorkbenchCandidate & {
      author?: string;
    };
    key: string;
    already: boolean;
  }[];
  refs: WorkbenchRefs | null;
  saving: boolean;
  onAdd: (refs: WorkbenchRefs) => Promise<boolean>;
  notes?: string[];
}) {
  const {t} = useI18n();
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [err, setErr] = useState('');
  const chosen = items.filter((x) => !x.already && picked.has(x.key)).map((x) => x.c);
  const label = (c: WorkbenchCandidate) =>
    `${t(`plan.wbEv.${c.kind}`)} · ${c.repository}${c.kind === 'commit' ? '@' + (c.sha || '').slice(0, 7) : '#' + c.number}${c.title ? ' ' + c.title : ''}`;
  const when = (at: string) =>
    (/^\d{4}-(\d{2}-\d{2})T(\d{2}:\d{2})/.exec(at || '') || []).slice(1).join(' ');
  async function add() {
    setErr('');
    const next = mergeCandidates(refs, chosen);
    const found = validateWorkbenchRefs(next);
    if (found.length) {
      setErr(t(`plan.wbErr.${found[0].reason}`));
      return;
    }
    if (await onAdd(next)) setPicked(new Set());
  }
  return (
    <View
      style={{gap: 6, padding: 10, borderRadius: 8, borderWidth: 1, borderColor: colors.border}}
    >
      <PanelTitle text={title} />
      {(notes || []).map((n, i) => (
        <Text key={i} style={{fontSize: 11.5, color: colors.muted}}>
          {n}
        </Text>
      ))}
      {items.map(({c, key, already}) => {
        const on = already || picked.has(key);
        const sub = [when(c.at), c.author].filter(Boolean).join(' · ');
        return (
          <Pressable
            key={key}
            disabled={already}
            accessibilityRole="checkbox"
            accessibilityState={{checked: on, disabled: already}}
            onPress={() =>
              setPicked((prev) => {
                const n = new Set(prev);
                if (n.has(key)) n.delete(key);
                else n.add(key);
                return n;
              })
            }
            style={{flexDirection: 'row', gap: 6, alignItems: 'center', opacity: already ? 0.5 : 1}}
          >
            <Text style={{fontSize: 13, color: on ? colors.brand : colors.muted}}>
              {on ? '☑' : '☐'}
            </Text>
            <View style={{flex: 1, minWidth: 0}}>
              <Text style={{fontSize: 12, color: colors.text}} numberOfLines={1}>
                {label(c)}
              </Text>
              {sub ? (
                <Text style={{fontSize: 11, color: colors.muted}} numberOfLines={1}>
                  {sub}
                </Text>
              ) : null}
            </View>
            {already ? (
              <Text style={{fontSize: 11, color: colors.muted}}>
                {t('plan.wbCandidatesAlready')}
              </Text>
            ) : null}
          </Pressable>
        );
      })}
      {err ? <Text style={{color: colors.red, fontSize: 12}}>{err}</Text> : null}
      <Pressable
        disabled={saving || !chosen.length}
        onPress={() => void add()}
        style={{
          alignSelf: 'flex-start',
          paddingHorizontal: 12,
          paddingVertical: 5,
          borderRadius: 6,
          backgroundColor: chosen.length ? colors.brand : colors.border,
        }}
      >
        <Text style={{color: '#fff', fontSize: 12, fontWeight: '600'}}>
          {t('plan.wbCandidatesAdd')}
          {chosen.length ? ` (${chosen.length})` : ''}
        </Text>
      </Pressable>
    </View>
  );
}
