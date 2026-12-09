import React, {useCallback, useEffect, useMemo, useRef, useState} from 'react';
import {
  ActivityIndicator,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  useWindowDimensions,
  View,
} from 'react-native';
import {Avatar} from '../../components/Avatar';
import {Icon} from '../../components/Icon';
import type {ChatChannelUI, Member} from '../../data/chat';
import {type Locale, useI18n} from '../../i18n';
import {type ChatSearchHit, searchChatHistory} from '../../shared/api/endpoints';
import {colors, radii, typography} from '../../theme/tokens';
import {jstDayKey, jstDayRangeMillis, jstStartOfTodayMillis} from './chatSearchJst';
import {useQueryClient} from '@tanstack/react-query';
type SearchScope = 'all' | 'channel';
type DateRange = 'all' | 'today' | 'week' | 'month' | `date:${string}`;
type MediaType = 'all' | 'image' | 'video' | 'audio' | 'file' | 'link';
const RECENT_SEARCH_KEY = 'jclaw.chat.recent-searches';
function readRecentSearches(): string[] {
  if (typeof localStorage === 'undefined') return [];
  try {
    const value = JSON.parse(localStorage.getItem(RECENT_SEARCH_KEY) || '[]');
    return Array.isArray(value)
      ? value
          .map((item) => String(item || '').trim())
          .filter(Boolean)
          .slice(0, 6)
      : [];
  } catch {
    return [];
  }
}
function saveRecentSearch(query: string, current: string[]) {
  const next = [query, ...current.filter((item) => item !== query)].slice(0, 6);
  if (typeof localStorage !== 'undefined') {
    try {
      localStorage.setItem(RECENT_SEARCH_KEY, JSON.stringify(next));
    } catch {}
  }
  return next;
}
function rangeBounds(range: DateRange): {
  from?: number;
  to?: number;
} {
  if (range === 'all') return {};
  if (range.startsWith('date:')) {
    return jstDayRangeMillis(range.slice(5)) || {};
  }
  if (range === 'today') {
    return {from: jstStartOfTodayMillis(), to: Date.now()};
  }
  const days = range === 'week' ? 7 : 30;
  return {from: Date.now() - days * 24 * 60 * 60 * 1000};
}
function dateKey(date: Date): string {
  return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`;
}
function postMatchesType(post: any, type: MediaType): boolean {
  if (type === 'all') return true;
  if (type === 'link') return /https?:\/\/|www\./i.test(String(post?.message || ''));
  const attachments = Array.isArray(post?.attachments) ? post.attachments : [];
  return attachments.some((attachment: any) => {
    const kind = String(attachment?.kind || '').toLowerCase();
    const mime = String(attachment?.mime_type || attachment?.mimeType || '').toLowerCase();
    if (type === 'file')
      return !['image', 'video', 'audio'].includes(kind) && !/^(image|video|audio)\//.test(mime);
    return kind === type || mime.startsWith(`${type}/`);
  });
}
function resultTime(value: number, locale: Locale) {
  if (!value) return '';
  return new Intl.DateTimeFormat(locale, {
    timeZone: 'Asia/Tokyo',
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  }).format(new Date(value));
}
function highlightedSegments(text: string, query: string) {
  const terms = Array.from(new Set(query.trim().toLowerCase().split(/\s+/).filter(Boolean))).sort(
    (a, b) => b.length - a.length,
  );
  if (!terms.length) return [{text, highlighted: false}];
  const lower = text.toLowerCase();
  const segments: {
    text: string;
    highlighted: boolean;
  }[] = [];
  let cursor = 0;
  while (cursor < text.length) {
    let nextIndex = -1;
    let nextTerm = '';
    for (const term of terms) {
      const index = lower.indexOf(term, cursor);
      if (index >= 0 && (nextIndex < 0 || index < nextIndex)) {
        nextIndex = index;
        nextTerm = term;
      }
    }
    if (nextIndex < 0) {
      segments.push({text: text.slice(cursor), highlighted: false});
      break;
    }
    if (nextIndex > cursor) {
      segments.push({text: text.slice(cursor, nextIndex), highlighted: false});
    }
    segments.push({
      text: text.slice(nextIndex, nextIndex + nextTerm.length),
      highlighted: true,
    });
    cursor = nextIndex + nextTerm.length;
  }
  return segments;
}
export function ChatSearchPanel({
  initialScope,
  currentChannel,
  channels,
  contacts,
  viewerUsername,
  globalSenders,
  currentSenders,
  selectedPostId,
  onClose,
  onOpenResult,
}: {
  initialScope: SearchScope;
  currentChannel?: ChatChannelUI;
  channels: ChatChannelUI[];
  contacts: Member[];
  viewerUsername?: string;
  globalSenders?: Member[];
  currentSenders?: Member[];
  selectedPostId?: string;
  onClose: () => void;
  onOpenResult: (hit: ChatSearchHit) => void;
}) {
  const {t, locale} = useI18n();
  const queryClient = useQueryClient();
  const {width} = useWindowDimensions();
  const scope = initialScope;
  const [query, setQuery] = useState('');
  const [sender, setSender] = useState('');
  const [senderOpen, setSenderOpen] = useState(false);
  const [senderQuery, setSenderQuery] = useState('');
  const [dateRange, setDateRange] = useState<DateRange>('all');
  const [mediaType, setMediaType] = useState<MediaType>('all');
  const [calendarOpen, setCalendarOpen] = useState(false);
  const [items, setItems] = useState<ChatSearchHit[]>([]);
  const [nextCursor, setNextCursor] = useState('');
  const [loading, setLoading] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState('');
  const [recent, setRecent] = useState(readRecentSearches);
  const requestSequence = useRef(0);
  const channelById = useMemo(
    () => new Map(channels.map((channel) => [channel.id, channel])),
    [channels],
  );
  const senderContacts = useMemo(() => {
    const members = [...(scope === 'channel' ? currentSenders || [] : globalSenders || contacts)];
    if (viewerUsername && !members.some((contact) => contact.username === viewerUsername))
      members.unshift({username: viewerUsername, display_name: t('chat.me'), is_self: true});
    return members.filter(
      (contact, index, list) =>
        list.findIndex((item) => item.username.toLowerCase() === contact.username.toLowerCase()) ===
        index,
    );
  }, [contacts, currentSenders, globalSenders, scope, t, viewerUsername]);
  useEffect(() => {
    if (sender && !senderContacts.some((contact) => contact.username === sender)) setSender('');
  }, [sender, senderContacts]);
  const selectedSender = useMemo(
    () => senderContacts.find((contact) => contact.username === sender),
    [senderContacts, sender],
  );
  const visibleSenders = useMemo(() => {
    const needle = senderQuery.trim().toLocaleLowerCase();
    if (!needle) return senderContacts;
    return senderContacts.filter((contact) =>
      `${contact.display_name || ''} ${contact.username}`.toLocaleLowerCase().includes(needle),
    );
  }, [senderContacts, senderQuery]);
  const executeSearch = useCallback(
    async (cursor = '', append = false) => {
      const cleanQuery = query.trim();
      const hasFilter = !!sender || dateRange !== 'all' || mediaType !== 'all';
      if (!cleanQuery && !hasFilter) {
        setItems([]);
        setNextCursor('');
        setError('');
        return;
      }
      const sequence = ++requestSequence.current;
      append ? setLoadingMore(true) : setLoading(true);
      setError('');
      const range = rangeBounds(dateRange);
      const needle = cleanQuery.toLocaleLowerCase();
      const localItems = queryClient
        .getQueriesData<any>({queryKey: ['chat-msgs']})
        .flatMap(([key, data]) => {
          const channelId = String((key as unknown[])[1] || '');
          if (!channelById.has(channelId)) return [];
          if (scope === 'channel' && channelId !== currentChannel?.id) return [];
          return (Array.isArray(data?.posts) ? data.posts : []).map((post: any) => ({
            post,
            channelId,
          }));
        })
        .filter(({post}) => {
          const text =
            `${String(post?.message || '')} ${(post?.attachments || []).map((attachment: any) => attachment?.name || '').join(' ')}`.toLocaleLowerCase();
          const username = String(post?.username || post?.user_id || '').toLowerCase();
          const at = Number(post?.create_at || 0);
          return (
            (!needle || text.includes(needle)) &&
            (!sender || username === sender.toLowerCase()) &&
            (!range.from || at >= range.from) &&
            (!range.to || at <= range.to) &&
            postMatchesType(post, mediaType)
          );
        })
        .map(
          ({post, channelId}) =>
            ({
              post_id: String(post?.id || ''),
              channel_id: channelId,
              user_id: String(post?.user_id || ''),
              username: String(post?.username || post?.user_id || ''),
              display_name: String(post?.display_name || post?.username || ''),
              message: String(post?.message || ''),
              create_at: Number(post?.create_at || 0),
              attachments: Array.isArray(post?.attachments) ? post.attachments : [],
            }) as ChatSearchHit,
        )
        .filter((item) => item.post_id)
        .sort((a, b) => b.create_at - a.create_at);
      try {
        const response = await searchChatHistory({
          query: cleanQuery,
          channelId: scope === 'channel' ? currentChannel?.id : undefined,
          sender: sender || undefined,
          type: mediaType,
          ...range,
          cursor: cursor || undefined,
          limit: 20,
        });
        if (sequence !== requestSequence.current) return;
        setItems((current) => {
          const initial = append ? current : localItems;
          const byId = new Map(initial.map((item) => [`${item.channel_id}:${item.post_id}`, item]));
          for (const item of response.items || [])
            byId.set(`${item.channel_id}:${item.post_id}`, item);
          return Array.from(byId.values()).sort((a, b) => b.create_at - a.create_at);
        });
        setNextCursor(String(response.next_cursor || ''));
        if (cleanQuery) setRecent((current) => saveRecentSearch(cleanQuery, current));
      } catch (cause: any) {
        if (sequence !== requestSequence.current) return;
        setError(localItems.length ? '' : String(cause?.message || t('chat.searchFailed')));
        if (!append) setItems(localItems);
      } finally {
        if (sequence === requestSequence.current) {
          setLoading(false);
          setLoadingMore(false);
        }
      }
    },
    [channelById, currentChannel?.id, dateRange, mediaType, query, queryClient, scope, sender, t],
  );
  useEffect(() => {
    const cleanQuery = query.trim();
    requestSequence.current += 1;
    const hasFilter = !!sender || dateRange !== 'all' || mediaType !== 'all';
    if (!cleanQuery && !hasFilter) {
      setItems([]);
      setNextCursor('');
      setError('');
      setLoading(false);
      return;
    }
    const timer = setTimeout(() => void executeSearch(), 350);
    return () => clearTimeout(timer);
  }, [executeSearch, query, scope, sender, dateRange, mediaType]);
  const selectedIndex = selectedPostId
    ? items.findIndex((item) => item.post_id === selectedPostId)
    : -1;
  const dateOptions: {
    key: DateRange;
    label: string;
  }[] = [
    {key: 'all', label: t('chat.searchDateAll')},
    {key: 'today', label: t('chat.searchDateToday')},
    {key: 'week', label: t('chat.searchDateWeek')},
    {key: 'month', label: t('chat.searchDateMonth')},
  ];
  const typeOptions: {
    key: MediaType;
    label: string;
  }[] = [
    {key: 'all', label: t('chat.searchTypeAll')},
    {key: 'image', label: t('chat.searchTypeImage')},
    {key: 'video', label: t('chat.searchTypeVideo')},
    {key: 'audio', label: t('chat.searchTypeAudio')},
    {key: 'file', label: t('chat.searchTypeFile')},
    {key: 'link', label: t('chat.searchTypeLink')},
  ];
  return (
    <View
      testID="chat-search-panel"
      style={[styles.panel, width < 980 && styles.panelOverlay, width < 520 && styles.panelNarrow]}
    >
      <View style={styles.header}>
        <Text style={styles.title}>{t('chat.searchRecords')}</Text>
        <Pressable
          style={styles.iconButton}
          onPress={onClose}
          accessibilityLabel={t('common.close')}
        >
          <Icon name="close" size={18} color={colors.text2} />
        </Pressable>
      </View>

      <View style={styles.searchBox}>
        <Icon name="search" size={17} color={colors.muted} />
        <TextInput
          autoFocus
          value={query}
          onChangeText={setQuery}
          onSubmitEditing={() => void executeSearch()}
          placeholder={t('chat.searchPlaceholder')}
          placeholderTextColor={colors.muted}
          style={styles.input}
        />
        {query ? (
          <Pressable style={styles.inputClear} onPress={() => setQuery('')}>
            <Icon name="close" size={14} color={colors.muted} />
          </Pressable>
        ) : null}
      </View>

      <View style={styles.scopeNotice}>
        <Icon name="check" size={13} color={colors.muted} />
        <Text style={styles.scopeNoticeText}>
          {scope === 'channel' ? t('chat.searchScopeCurrent') : t('chat.searchScopeAll')}
        </Text>
      </View>

      <View style={styles.filterToolbar}>
        <ScrollView
          horizontal
          showsHorizontalScrollIndicator={false}
          contentContainerStyle={styles.typeRow}
        >
          {typeOptions.map((option) => (
            <Pressable
              key={option.key}
              style={[styles.typeTab, mediaType === option.key && styles.typeTabOn]}
              onPress={() => setMediaType(option.key)}
            >
              <Text style={[styles.typeText, mediaType === option.key && styles.typeTextOn]}>
                {option.label}
              </Text>
            </Pressable>
          ))}
        </ScrollView>
      </View>
      <View style={styles.filterMenuRow}>
        <Pressable
          style={[
            styles.filterMenuButton,
            (calendarOpen || dateRange !== 'all') && styles.filterMenuButtonOn,
          ]}
          onPress={() => {
            setCalendarOpen((open) => !open);
            setSenderOpen(false);
          }}
        >
          <View
            style={[
              styles.filterMenuIcon,
              (calendarOpen || dateRange !== 'all') && styles.filterMenuIconOn,
            ]}
          >
            <Icon
              name="calendar"
              size={15}
              color={calendarOpen || dateRange !== 'all' ? colors.brand : colors.text2}
            />
          </View>
          <View style={styles.filterMenuCopy}>
            <Text style={styles.filterMenuLabel}>{t('chat.searchDateLabel')}</Text>
            <Text
              style={[styles.filterMenuValue, dateRange !== 'all' && styles.filterMenuValueOn]}
              numberOfLines={1}
            >
              {dateRange.startsWith('date:')
                ? dateRange.slice(5)
                : dateOptions.find((option) => option.key === dateRange)?.label}
            </Text>
          </View>
          <Icon name="chevronDown" size={14} color={colors.muted} />
        </Pressable>
        <Pressable
          style={[styles.filterMenuButton, (senderOpen || !!sender) && styles.filterMenuButtonOn]}
          onPress={() => {
            setSenderOpen((open) => !open);
            setCalendarOpen(false);
            setSenderQuery('');
          }}
        >
          <View
            style={[styles.filterMenuIcon, (senderOpen || !!sender) && styles.filterMenuIconOn]}
          >
            {selectedSender ? (
              <Avatar
                name={selectedSender.display_name || selectedSender.username}
                username={selectedSender.username}
                size={22}
              />
            ) : (
              <Icon
                name="user"
                size={15}
                color={senderOpen || sender ? colors.brand : colors.text2}
              />
            )}
          </View>
          <View style={styles.filterMenuCopy}>
            <Text style={styles.filterMenuLabel}>{t('chat.searchSenderLabel')}</Text>
            <Text
              style={[styles.filterMenuValue, !!sender && styles.filterMenuValueOn]}
              numberOfLines={1}
            >
              {selectedSender?.display_name ||
                selectedSender?.username ||
                t('chat.searchSenderAll')}
            </Text>
          </View>
          <Icon name="chevronDown" size={14} color={colors.muted} />
        </Pressable>
      </View>

      {calendarOpen ? (
        <SearchCalendar
          value={dateRange}
          quickOptions={dateOptions}
          onChange={(value) => {
            setDateRange(value);
            setCalendarOpen(false);
          }}
        />
      ) : null}

      {senderOpen ? (
        <View style={styles.senderPicker}>
          <View style={styles.senderSearchBox}>
            <Icon name="search" size={14} color={colors.muted} />
            <TextInput
              autoFocus
              value={senderQuery}
              onChangeText={setSenderQuery}
              placeholder={t('chat.searchSenderPlaceholder')}
              placeholderTextColor={colors.muted}
              style={styles.senderSearchInput}
            />
            {senderQuery ? (
              <Pressable onPress={() => setSenderQuery('')}>
                <Icon name="close" size={13} color={colors.muted} />
              </Pressable>
            ) : null}
          </View>
          <ScrollView style={styles.senderList} keyboardShouldPersistTaps="handled">
            <Pressable
              style={[styles.senderOption, !sender && styles.senderOptionOn]}
              onPress={() => {
                setSender('');
                setSenderOpen(false);
                setSenderQuery('');
              }}
            >
              <View style={styles.senderAllAvatar}>
                <Icon name="user" size={15} color={colors.text2} />
              </View>
              <View style={styles.senderOptionCopy}>
                <Text style={styles.senderOptionName}>{t('chat.searchSenderAll')}</Text>
                <Text style={styles.senderOptionAccount}>{t('chat.searchSenderUnrestricted')}</Text>
              </View>
              {!sender ? <Icon name="check" size={15} color={colors.brand} /> : null}
            </Pressable>
            {visibleSenders.map((contact) => {
              const active = sender === contact.username;
              const name = contact.is_self
                ? t('chat.me')
                : contact.display_name || contact.username;
              return (
                <Pressable
                  key={contact.username}
                  style={[styles.senderOption, active && styles.senderOptionOn]}
                  onPress={() => {
                    setSender(contact.username);
                    setSenderOpen(false);
                    setSenderQuery('');
                  }}
                >
                  <Avatar name={name} username={contact.username} size={28} />
                  <View style={styles.senderOptionCopy}>
                    <Text style={styles.senderOptionName} numberOfLines={1}>
                      {name}
                    </Text>
                    <Text style={styles.senderOptionAccount} numberOfLines={1}>
                      @{contact.username}
                    </Text>
                  </View>
                  {active ? <Icon name="check" size={15} color={colors.brand} /> : null}
                </Pressable>
              );
            })}
            {!visibleSenders.length ? (
              <Text style={styles.senderEmpty}>{t('chat.searchSenderEmpty')}</Text>
            ) : null}
          </ScrollView>
        </View>
      ) : null}

      {!query.trim() && !sender && dateRange === 'all' && mediaType === 'all' ? (
        <View style={styles.recentWrap}>
          <View style={styles.recentHeader}>
            <Text style={styles.sectionTitle}>{t('chat.searchRecent')}</Text>
            {recent.length ? (
              <Pressable
                onPress={() => {
                  setRecent([]);
                  if (typeof localStorage !== 'undefined')
                    localStorage.removeItem(RECENT_SEARCH_KEY);
                }}
              >
                <Text style={styles.clearText}>{t('common.clear')}</Text>
              </Pressable>
            ) : null}
          </View>
          <View style={styles.recentTerms}>
            {recent.map((term) => (
              <Pressable key={term} style={styles.recentTerm} onPress={() => setQuery(term)}>
                <Icon name="clock" size={14} color={colors.muted} />
                <Text style={styles.recentTermText} numberOfLines={1}>
                  {term}
                </Text>
              </Pressable>
            ))}
          </View>
        </View>
      ) : (
        <ScrollView
          style={styles.results}
          contentContainerStyle={styles.resultsInner}
          keyboardShouldPersistTaps="handled"
        >
          {loading ? (
            <View style={styles.state}>
              <ActivityIndicator color={colors.brand} />
            </View>
          ) : error ? (
            <Pressable style={styles.state} onPress={() => void executeSearch()}>
              <Text style={styles.errorText}>{error}</Text>
              <Text style={styles.retryText}>{t('common.retry')}</Text>
            </Pressable>
          ) : !items.length ? (
            <View style={styles.state}>
              <Icon name="search" size={24} color={colors.muted} />
              <Text style={styles.emptyText}>{t('chat.searchNoResults')}</Text>
            </View>
          ) : (
            <>
              {items.map((item) => {
                const channel = channelById.get(item.channel_id);
                const selected = item.post_id === selectedPostId;
                return (
                  <Pressable
                    key={item.post_id}
                    testID={`chat-search-result-${item.post_id}`}
                    style={[styles.resultRow, selected && styles.resultRowOn]}
                    onPress={() => onOpenResult(item)}
                  >
                    <Avatar
                      name={item.display_name || item.username || item.user_id}
                      username={item.username}
                      size={34}
                    />
                    <View style={styles.resultBody}>
                      <View style={styles.resultMeta}>
                        <Text style={styles.resultSender} numberOfLines={1}>
                          {item.display_name || item.username || t('chat.searchUnknownSender')}
                        </Text>
                        <Text style={styles.resultTime}>{resultTime(item.create_at, locale)}</Text>
                      </View>
                      <Text style={styles.resultMessage} numberOfLines={3}>
                        {highlightedSegments(item.message, query).map((segment, index) => (
                          <Text
                            key={`${item.post_id}-${index}`}
                            style={segment.highlighted ? styles.highlight : undefined}
                          >
                            {segment.text}
                          </Text>
                        ))}
                      </Text>
                      <Text style={styles.resultChannel} numberOfLines={1}>
                        {channel?.name || t('chat.searchUnknownConversation')}
                      </Text>
                    </View>
                  </Pressable>
                );
              })}
              {nextCursor ? (
                <Pressable
                  style={styles.loadMore}
                  disabled={loadingMore}
                  onPress={() => void executeSearch(nextCursor, true)}
                >
                  {loadingMore ? (
                    <ActivityIndicator size="small" color={colors.brand} />
                  ) : (
                    <Text style={styles.loadMoreText}>{t('common.loadMore')}</Text>
                  )}
                </Pressable>
              ) : null}
            </>
          )}
        </ScrollView>
      )}

      {selectedIndex >= 0 ? (
        <View style={styles.navigator}>
          <Text style={styles.navigatorCount}>
            {selectedIndex + 1} / {items.length}
          </Text>
          <Pressable
            disabled={selectedIndex <= 0}
            style={[styles.navigatorButton, selectedIndex <= 0 && styles.disabled]}
            onPress={() => onOpenResult(items[selectedIndex - 1])}
          >
            <Icon name="chevronUp" size={17} color={colors.text2} />
          </Pressable>
          <Pressable
            disabled={selectedIndex >= items.length - 1}
            style={[styles.navigatorButton, selectedIndex >= items.length - 1 && styles.disabled]}
            onPress={() => onOpenResult(items[selectedIndex + 1])}
          >
            <Icon name="chevronDown" size={17} color={colors.text2} />
          </Pressable>
        </View>
      ) : null}
    </View>
  );
}
function SearchCalendar({
  value,
  quickOptions,
  onChange,
}: {
  value: DateRange;
  quickOptions: {
    key: DateRange;
    label: string;
  }[];
  onChange: (value: DateRange) => void;
}) {
  const selectedKey = value.startsWith('date:') ? value.slice(5) : '';
  const initial = new Date(`${selectedKey || jstDayKey()}T00:00:00`);
  const [view, setView] = useState(new Date(initial.getFullYear(), initial.getMonth(), 1));
  const year = view.getFullYear();
  const month = view.getMonth();
  const firstWeekday = new Date(year, month, 1).getDay();
  const days = new Date(year, month + 1, 0).getDate();
  const cells = Array.from({length: Math.ceil((firstWeekday + days) / 7) * 7}, (_, index) => {
    const day = index - firstWeekday + 1;
    return day > 0 && day <= days ? day : 0;
  });
  const weekdays = Array.from({length: 7}, (_, index) =>
    new Intl.DateTimeFormat(undefined, {weekday: 'narrow'}).format(new Date(2026, 7, 2 + index)),
  );
  const monthLabel = new Intl.DateTimeFormat(undefined, {year: 'numeric', month: 'long'}).format(
    view,
  );
  const todayKey = jstDayKey();
  return (
    <View style={styles.calendar}>
      <View style={styles.calendarQuick}>
        {quickOptions.map((option) => (
          <Pressable
            key={option.key}
            style={[styles.quickChip, value === option.key && styles.quickChipOn]}
            onPress={() => onChange(option.key)}
          >
            <Text style={[styles.quickText, value === option.key && styles.quickTextOn]}>
              {option.label}
            </Text>
          </Pressable>
        ))}
      </View>
      <View style={styles.calendarMonthHead}>
        <Pressable
          style={styles.calendarArrow}
          onPress={() => setView(new Date(year, month - 1, 1))}
        >
          <Icon name="chevronLeft" size={15} color={colors.text2} />
        </Pressable>
        <Text style={styles.calendarMonth}>{monthLabel}</Text>
        <Pressable
          style={styles.calendarArrow}
          onPress={() => setView(new Date(year, month + 1, 1))}
        >
          <Icon name="chevronRight" size={15} color={colors.text2} />
        </Pressable>
      </View>
      <View style={styles.calendarWeek}>
        {weekdays.map((label, index) => (
          <Text key={`${label}:${index}`} style={styles.calendarWeekday}>
            {label}
          </Text>
        ))}
      </View>
      <View style={styles.calendarGrid}>
        {cells.map((day, index) => {
          const key = day ? dateKey(new Date(year, month, day)) : '';
          const selected = !!key && key === selectedKey;
          const future = !!key && key > todayKey;
          return (
            <Pressable
              key={`${year}-${month}-${index}`}
              style={styles.calendarCell}
              disabled={!day || future}
              onPress={() => onChange(`date:${key}`)}
            >
              {day ? (
                <View style={[styles.calendarDay, selected && styles.calendarDayOn]}>
                  <Text
                    style={[
                      styles.calendarDayText,
                      selected && styles.calendarDayTextOn,
                      future && styles.calendarDayDisabled,
                    ]}
                  >
                    {day}
                  </Text>
                </View>
              ) : null}
            </Pressable>
          );
        })}
      </View>
    </View>
  );
}
const styles = StyleSheet.create({
  panel: {
    width: 400,
    maxWidth: '42%',
    minWidth: 340,
    backgroundColor: colors.surface,
    borderLeftWidth: StyleSheet.hairlineWidth,
    borderLeftColor: colors.border,
  },
  panelOverlay: {
    position: 'absolute',
    zIndex: 20,
    right: 0,
    top: 0,
    bottom: 0,
    maxWidth: '100%',
    shadowColor: '#000',
    shadowOpacity: 0.14,
    shadowRadius: 18,
    shadowOffset: {width: -5, height: 0},
  },
  panelNarrow: {width: '100%', minWidth: 0},
  header: {
    height: 54,
    paddingHorizontal: 18,
    flexDirection: 'row',
    alignItems: 'center',
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  title: {flex: 1, fontSize: 16, fontWeight: typography.weight.bold, color: colors.text},
  iconButton: {
    width: 30,
    height: 30,
    alignItems: 'center',
    justifyContent: 'center',
    borderRadius: radii.control,
  },
  searchBox: {
    height: 42,
    marginHorizontal: 16,
    marginTop: 14,
    paddingHorizontal: 12,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    borderRadius: 7,
    backgroundColor: '#f2f3f5',
  },
  input: {flex: 1, minWidth: 0, paddingVertical: 0, fontSize: 14, color: colors.text},
  inputClear: {width: 24, height: 24, alignItems: 'center', justifyContent: 'center'},
  segmented: {
    height: 35,
    marginHorizontal: 14,
    marginTop: 10,
    flexDirection: 'row',
    padding: 3,
    borderRadius: radii.control,
    backgroundColor: colors.surface2,
  },
  segment: {flex: 1, alignItems: 'center', justifyContent: 'center', borderRadius: 5},
  segmentOn: {backgroundColor: colors.surface},
  segmentText: {fontSize: 12, color: colors.text2},
  segmentTextOn: {color: colors.text, fontWeight: typography.weight.medium},
  scopeNotice: {
    height: 30,
    marginHorizontal: 18,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
  },
  scopeNoticeText: {fontSize: 11, color: colors.muted},
  filterToolbar: {
    height: 42,
    paddingHorizontal: 16,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  typeRow: {flexGrow: 1, alignItems: 'center', justifyContent: 'space-between'},
  typeTab: {
    height: 42,
    minWidth: 46,
    paddingHorizontal: 8,
    alignItems: 'center',
    justifyContent: 'center',
    borderBottomWidth: 2,
    borderBottomColor: 'transparent',
  },
  typeTabOn: {borderBottomColor: colors.brand},
  typeText: {fontSize: 12, color: colors.text2},
  typeTextOn: {color: colors.brand, fontWeight: typography.weight.medium},
  filterMenuRow: {
    height: 62,
    paddingHorizontal: 16,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    backgroundColor: colors.surface,
  },
  filterMenuButton: {
    height: 44,
    flex: 1,
    minWidth: 0,
    paddingHorizontal: 9,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    borderRadius: 7,
    backgroundColor: '#f5f6f7',
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: 'transparent',
  },
  filterMenuButtonOn: {backgroundColor: '#f0f8f3', borderColor: '#c6e3d0'},
  filterMenuIcon: {
    width: 26,
    height: 26,
    borderRadius: 13,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: '#e8eaed',
  },
  filterMenuIconOn: {backgroundColor: '#dff2e6'},
  filterMenuCopy: {flex: 1, minWidth: 0},
  filterMenuLabel: {fontSize: 9.5, color: colors.muted},
  filterMenuValue: {
    marginTop: 2,
    fontSize: 12,
    color: colors.text2,
    fontWeight: typography.weight.medium,
  },
  filterMenuValueOn: {color: colors.brand},
  calendar: {
    paddingHorizontal: 14,
    paddingTop: 7,
    paddingBottom: 10,
    backgroundColor: colors.surface,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  calendarQuick: {
    minHeight: 32,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 5,
  },
  quickChip: {
    height: 26,
    paddingHorizontal: 9,
    alignItems: 'center',
    justifyContent: 'center',
    borderRadius: 6,
    backgroundColor: colors.surface2,
  },
  quickChipOn: {backgroundColor: colors.brandSoft},
  quickText: {fontSize: 10.5, color: colors.text2},
  quickTextOn: {color: colors.brand, fontWeight: typography.weight.medium},
  calendarMonthHead: {
    width: '100%',
    maxWidth: 330,
    alignSelf: 'center',
    height: 36,
    marginTop: 3,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
  },
  calendarArrow: {
    width: 28,
    height: 28,
    borderRadius: 6,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface2,
  },
  calendarMonth: {fontSize: 12.5, color: colors.text, fontWeight: typography.weight.bold},
  calendarWeek: {
    width: '100%',
    maxWidth: 330,
    alignSelf: 'center',
    height: 23,
    flexDirection: 'row',
    alignItems: 'center',
  },
  calendarWeekday: {width: '14.2857%', textAlign: 'center', fontSize: 10.5, color: colors.muted},
  calendarGrid: {
    width: '100%',
    maxWidth: 330,
    alignSelf: 'center',
    flexDirection: 'row',
    flexWrap: 'wrap',
  },
  calendarCell: {width: '14.2857%', height: 31, alignItems: 'center', justifyContent: 'center'},
  calendarDay: {
    width: 27,
    height: 27,
    borderRadius: 6,
    alignItems: 'center',
    justifyContent: 'center',
  },
  calendarDayOn: {backgroundColor: colors.brand},
  calendarDayText: {fontSize: 11.5, color: colors.text2},
  calendarDayTextOn: {color: '#fff', fontWeight: typography.weight.bold},
  calendarDayDisabled: {color: '#c9cdd3'},
  senderPicker: {
    paddingHorizontal: 16,
    paddingTop: 8,
    paddingBottom: 10,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    backgroundColor: '#fafbfc',
  },
  senderSearchBox: {
    height: 34,
    paddingHorizontal: 9,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 7,
    borderRadius: 6,
    backgroundColor: colors.surface2,
  },
  senderSearchInput: {flex: 1, minWidth: 0, paddingVertical: 0, fontSize: 12.5, color: colors.text},
  senderList: {maxHeight: 216, marginTop: 5},
  senderOption: {
    height: 48,
    paddingHorizontal: 8,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    borderRadius: 5,
  },
  senderOptionOn: {backgroundColor: colors.brandSoft},
  senderAllAvatar: {
    width: 28,
    height: 28,
    borderRadius: 14,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface2,
  },
  senderOptionCopy: {flex: 1, minWidth: 0},
  senderOptionName: {fontSize: 12.5, color: colors.text, fontWeight: typography.weight.medium},
  senderOptionAccount: {marginTop: 1, fontSize: 10.5, color: colors.muted},
  senderEmpty: {paddingVertical: 18, textAlign: 'center', fontSize: 12, color: colors.muted},
  recentWrap: {paddingHorizontal: 16, paddingTop: 14},
  recentHeader: {flexDirection: 'row', alignItems: 'center', justifyContent: 'space-between'},
  sectionTitle: {fontSize: 12, color: colors.muted, fontWeight: typography.weight.medium},
  clearText: {fontSize: 12, color: colors.brand},
  recentTerms: {paddingTop: 8},
  recentTerm: {
    height: 38,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 9,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  recentTermText: {flex: 1, minWidth: 0, fontSize: 13, color: colors.text2},
  results: {flex: 1, borderTopWidth: StyleSheet.hairlineWidth, borderTopColor: colors.border},
  resultsInner: {flexGrow: 1},
  state: {minHeight: 180, padding: 24, alignItems: 'center', justifyContent: 'center', gap: 9},
  emptyText: {fontSize: 13, color: colors.muted},
  errorText: {fontSize: 12.5, lineHeight: 18, color: colors.red, textAlign: 'center'},
  retryText: {fontSize: 12, color: colors.brand},
  resultRow: {
    flexDirection: 'row',
    alignItems: 'flex-start',
    gap: 10,
    paddingHorizontal: 14,
    paddingVertical: 12,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  resultRowOn: {backgroundColor: colors.brandSoft},
  resultBody: {flex: 1, minWidth: 0},
  resultMeta: {flexDirection: 'row', alignItems: 'center', gap: 8},
  resultSender: {
    flex: 1,
    minWidth: 0,
    fontSize: 12.5,
    color: colors.text,
    fontWeight: typography.weight.medium,
  },
  resultTime: {fontSize: 10.5, color: colors.muted},
  resultMessage: {fontSize: 13, lineHeight: 19, color: colors.text2, marginTop: 4},
  highlight: {backgroundColor: '#fff0a6', color: colors.text, fontWeight: typography.weight.medium},
  resultChannel: {fontSize: 10.5, color: colors.muted, marginTop: 5},
  loadMore: {height: 42, alignItems: 'center', justifyContent: 'center'},
  loadMoreText: {fontSize: 12, color: colors.brand},
  navigator: {
    height: 44,
    paddingHorizontal: 14,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 7,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  navigatorCount: {flex: 1, fontSize: 11.5, color: colors.muted},
  navigatorButton: {
    width: 30,
    height: 30,
    borderRadius: radii.control,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface2,
  },
  disabled: {opacity: 0.35},
});
