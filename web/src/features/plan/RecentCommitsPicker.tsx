import React, {useState} from 'react';
import {Linking, Pressable, ScrollView, Text, TextInput, View} from 'react-native';
import {colors, radii} from '../../theme/tokens';
import {useI18n} from '../../i18n';
import {cachedDynamicTranslation, useDynamicTranslation} from '../../shared/i18n/dynamicText';
import {
  ActivityCandidate,
  WorkbenchRefs,
  mergeCandidates,
  validateWorkbenchRefs,
} from '../../data/workbenchTask';
import {
  RecentFilter,
  RecentItem,
  RecentSection,
  RepoGroup,
  candidateWhen,
  cleanTitle,
  filterRecent,
  groupRecent,
  pageOf,
  recentEmptyReason,
  repoGroup,
} from '../../data/recentCommits';
type Item = RecentItem<ActivityCandidate>;
const REPO_FILTERS: ('all' | RepoGroup)[] = ['all', 'web', 'backend', 'mobile', 'desktop'];
export function RecentCommitsPicker({
  items,
  refs,
  saving,
  onAdd,
  workDate,
  today,
  truncated,
  notice,
  stale,
  onRefresh,
}: {
  items: Item[];
  refs: WorkbenchRefs | null;
  saving: boolean;
  onAdd: (refs: WorkbenchRefs) => Promise<boolean>;
  workDate: string;
  today: string;
  truncated?: boolean;
  notice?: string;
  stale?: boolean;
  onRefresh: () => void;
}) {
  const {t, locale} = useI18n();
  const [day, setDay] = useState<'plan' | 'week'>('plan');
  const [repo, setRepo] = useState<'all' | RepoGroup>('all');
  const [query, setQuery] = useState('');
  const [page, setPage] = useState<Record<RecentSection, number>>({pr: 0, release: 0, commit: 0});
  const [open, setOpen] = useState<Record<RecentSection, boolean>>({
    pr: true,
    release: false,
    commit: false,
  });
  const [picked, setPicked] = useState<Map<string, ActivityCandidate>>(new Map());
  const [err, setErr] = useState('');
  const translated: Record<string, string> = {};
  for (const it of items) {
    const tr = cachedDynamicTranslation(cleanTitle(it.c.title), locale);
    if (tr) translated[it.key] = tr;
  }
  const filter: RecentFilter = {day, workDate, repo, query, translated};
  const groups = groupRecent(filterRecent(items, filter));
  const total = groups.pr.length + groups.release.length + groups.commit.length;
  const untranslatedHit = query.trim() !== '' && items.some((it) => !translated[it.key]);
  const toggle = (it: Item) =>
    setPicked((prev) => {
      const n = new Map(prev);
      if (n.has(it.key)) n.delete(it.key);
      else n.set(it.key, it.c);
      return n;
    });
  async function add() {
    setErr('');
    const next = mergeCandidates(refs, [...picked.values()]);
    const found = validateWorkbenchRefs(next);
    if (found.length) {
      setErr(t(`plan.wbErr.${found[0].reason}`));
      return;
    }
    if (await onAdd(next)) setPicked(new Map());
  }
  const chip = (on: boolean, label: string, onPress: () => void, key: string) => (
    <Pressable
      key={key}
      onPress={onPress}
      accessibilityRole="button"
      accessibilityState={{selected: on}}
      style={{
        paddingHorizontal: 9,
        paddingVertical: 3,
        borderRadius: 999,
        borderWidth: 1,
        borderColor: on ? colors.brand : colors.border,
        backgroundColor: on ? colors.brandSoft : 'transparent',
      }}
    >
      <Text style={{fontSize: 11.5, color: on ? colors.brand : colors.text2}}>{label}</Text>
    </Pressable>
  );
  const emptyReason = total === 0 ? recentEmptyReason(filter, {today, truncated}) : null;
  const emptyText =
    emptyReason === 'no_date'
      ? t('plan.wbRecentNoDate')
      : emptyReason === 'future'
        ? t('plan.wbRecentFuture')
        : emptyReason === 'none_today'
          ? t('plan.wbRecentNoneToday')
          : emptyReason === 'truncated'
            ? t('plan.wbRecentTruncatedNoMatch')
            : t('plan.wbRecentNoMatch');
  const section = (key: RecentSection, label: string) => {
    const list = groups[key];
    if (!list.length) return null;
    const pg = pageOf(list, page[key]);
    const isOpen = open[key];
    return (
      <View key={key} style={{gap: 6}}>
        <Pressable
          onPress={() => setOpen((o) => ({...o, [key]: !o[key]}))}
          style={{flexDirection: 'row', alignItems: 'center', gap: 4}}
        >
          <Text style={{fontSize: 12, fontWeight: '600', color: colors.text2}}>
            {isOpen ? '▾' : '▸'} {label} ({list.length})
          </Text>
        </Pressable>
        {isOpen ? (
          <>
            {pg.items.map((it) => (
              <RecentCard
                key={it.key}
                item={it}
                on={it.already || picked.has(it.key)}
                onToggle={() => toggle(it)}
              />
            ))}
            {pg.pages > 1 ? (
              <View style={{flexDirection: 'row', alignItems: 'center', gap: 10}}>
                <Pressable
                  disabled={pg.page === 0}
                  onPress={() => setPage((p) => ({...p, [key]: pg.page - 1}))}
                >
                  <Text style={{fontSize: 12, color: pg.page === 0 ? colors.muted : colors.brand}}>
                    {t('plan.wbRecentPrev')}
                  </Text>
                </Pressable>
                <Text style={{fontSize: 11.5, color: colors.muted}}>
                  {t('plan.wbRecentPage', {p: pg.page + 1, n: pg.pages})}
                </Text>
                <Pressable
                  disabled={pg.page >= pg.pages - 1}
                  onPress={() => setPage((p) => ({...p, [key]: pg.page + 1}))}
                >
                  <Text
                    style={{
                      fontSize: 12,
                      color: pg.page >= pg.pages - 1 ? colors.muted : colors.brand,
                    }}
                  >
                    {t('plan.wbRecentNext')}
                  </Text>
                </Pressable>
              </View>
            ) : null}
          </>
        ) : null}
      </View>
    );
  };
  const resetPages = () => setPage({pr: 0, release: 0, commit: 0});
  return (
    <View
      style={{gap: 8, padding: 10, borderRadius: 8, borderWidth: 1, borderColor: colors.border}}
    >
      <Text style={{fontWeight: '600', fontSize: 12.5, color: colors.text}}>
        {t('plan.wbActivityLabel')}
      </Text>
      <Text style={{fontSize: 11.5, color: colors.muted}}>
        {notice || t('plan.wbActivityNotice')}
      </Text>
      {stale ? (
        <Text style={{fontSize: 11.5, color: colors.muted}}>{t('plan.wbActivityStale')}</Text>
      ) : null}
      {truncated ? (
        <Text style={{fontSize: 11.5, color: colors.muted}}>{t('plan.wbActivityTruncated')}</Text>
      ) : null}

      <View style={{flexDirection: 'row', flexWrap: 'wrap', gap: 6}}>
        {chip(
          day === 'plan',
          t('plan.wbRecentDayPlan'),
          () => {
            setDay('plan');
            resetPages();
          },
          'd-plan',
        )}
        {chip(
          day === 'week',
          t('plan.wbRecentDayWeek'),
          () => {
            setDay('week');
            resetPages();
          },
          'd-week',
        )}
      </View>
      <View style={{flexDirection: 'row', flexWrap: 'wrap', gap: 6}}>
        {REPO_FILTERS.map((r) =>
          chip(
            repo === r,
            r === 'all' ? t('plan.wbRecentRepoAll') : t(`plan.wbRepo.${r}`),
            () => {
              setRepo(r);
              resetPages();
            },
            `r-${r}`,
          ),
        )}
      </View>
      <TextInput
        value={query}
        onChangeText={(v) => {
          setQuery(v);
          resetPages();
        }}
        placeholder={t('plan.wbRecentSearchPh')}
        autoCapitalize="none"
        autoCorrect={false}
        style={{
          borderWidth: 1,
          borderColor: colors.border,
          borderRadius: radii.control,
          paddingHorizontal: 8,
          paddingVertical: 5,
          fontSize: 12,
          color: colors.text,
        }}
      />
      {untranslatedHit ? (
        <Text style={{fontSize: 11, color: colors.muted}}>{t('plan.wbRecentSearchPartial')}</Text>
      ) : null}

      <ScrollView style={{maxHeight: 360}} contentContainerStyle={{gap: 10}}>
        {total === 0 ? (
          <View style={{gap: 6}}>
            <Text style={{fontSize: 12, color: colors.muted}}>{emptyText}</Text>
            {day === 'plan' ? (
              <View style={{flexDirection: 'row', gap: 12}}>
                <Pressable
                  onPress={() => {
                    setDay('week');
                    resetPages();
                  }}
                >
                  <Text style={{fontSize: 12, color: colors.brand}}>
                    {t('plan.wbRecentShowWeek')}
                  </Text>
                </Pressable>
                <Pressable onPress={onRefresh}>
                  <Text style={{fontSize: 12, color: colors.brand}}>
                    {t('plan.wbRecentRefresh')}
                  </Text>
                </Pressable>
              </View>
            ) : null}
          </View>
        ) : (
          <>
            {section('pr', t('plan.wbRecentPRs'))}
            {section('release', t('plan.wbRecentReleases'))}
            {section('commit', t('plan.wbRecentCommits'))}
          </>
        )}
      </ScrollView>
      {err ? <Text style={{color: colors.red, fontSize: 12}}>{err}</Text> : null}
      <Pressable
        disabled={saving || picked.size === 0}
        onPress={() => void add()}
        accessibilityRole="button"
        style={{
          alignSelf: 'flex-start',
          paddingHorizontal: 12,
          paddingVertical: 6,
          borderRadius: 6,
          backgroundColor: picked.size ? colors.brand : colors.border,
        }}
      >
        <Text style={{color: '#fff', fontSize: 12, fontWeight: '600'}}>
          {t('plan.wbRecentAdd', {n: picked.size})}
        </Text>
      </Pressable>
    </View>
  );
}
function RecentCard({item, on, onToggle}: {item: Item; on: boolean; onToggle: () => void}) {
  const {t, locale} = useI18n();
  const [raw, setRaw] = useState(false);
  const {c, already} = item;
  const title = cleanTitle(c.title);
  const tr = useDynamicTranslation(title, locale);
  const group = repoGroup(c.repository);
  const repoLabel = group === 'other' ? c.repository : t(`plan.wbRepo.${group}`);
  const ref = c.kind === 'commit' ? `@${(c.sha || '').slice(0, 7)}` : `#${c.number}`;
  return (
    <View style={{gap: 3, opacity: already ? 0.55 : 1}}>
      <Pressable
        disabled={already}
        onPress={onToggle}
        accessibilityRole="checkbox"
        accessibilityState={{checked: on, disabled: already}}
        style={{flexDirection: 'row', gap: 6, alignItems: 'flex-start'}}
      >
        <Text style={{fontSize: 13, color: on ? colors.brand : colors.muted}}>
          {on ? '☑' : '☐'}
        </Text>
        <View style={{flex: 1, minWidth: 0, gap: 2}}>
          <Text style={{fontSize: 12.5, color: colors.text}} numberOfLines={2}>
            {repoLabel}：{tr.text}
          </Text>
          <Text style={{fontSize: 11, color: colors.muted}} numberOfLines={1}>
            {[
              candidateWhen(c.at),
              t(`plan.wbEv.${c.kind}`),
              already ? t('plan.wbCandidatesAlready') : '',
            ]
              .filter(Boolean)
              .join(' · ')}
          </Text>
        </View>
      </Pressable>
      <View style={{flexDirection: 'row', gap: 10, paddingLeft: 19}}>
        {tr.status === 'failed' ? (
          <Pressable onPress={tr.retry}>
            <Text style={{fontSize: 11, color: colors.muted}}>
              {t('plan.wbRecentTranslateFailed')} ·{' '}
              <Text style={{color: colors.brand}}>{t('plan.wbRecentRetry')}</Text>
            </Text>
          </Pressable>
        ) : null}
        <Pressable onPress={() => setRaw((v) => !v)}>
          <Text style={{fontSize: 11, color: colors.brand}}>
            {raw ? t('plan.wbRecentHideRaw') : t('plan.wbRecentRaw')}
          </Text>
        </Pressable>
      </View>
      {raw ? (
        <View style={{paddingLeft: 19, gap: 2}}>
          <Text selectable style={{fontSize: 11.5, color: colors.text2}}>
            {c.repository}
            {ref} {c.title}
          </Text>
          {c.url && /^https:\/\//.test(c.url) ? (
            <Pressable
              accessibilityRole="link"
              onPress={() => Linking.openURL(c.url).catch(() => {})}
            >
              <Text style={{fontSize: 11.5, color: colors.brand}} numberOfLines={1}>
                {c.url}
              </Text>
            </Pressable>
          ) : null}
        </View>
      ) : null}
    </View>
  );
}
