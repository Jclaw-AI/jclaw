export type GroupMember = {
  username: string;
  display_name?: string;
  mm_uid?: string;
  department?: string;
  is_self?: boolean;
};
type GroupPost = {
  whoUsername?: string;
};
function normalizeUsername(value?: string) {
  return String(value || '')
    .trim()
    .replace(/^@/, '')
    .toLowerCase();
}
function normalizeDisplayName(value?: string) {
  return String(value || '')
    .replace(/\s+/g, '')
    .trim()
    .toLowerCase();
}
function uniqueUsernames(values: string[]) {
  return Array.from(new Set(values.map(normalizeUsername).filter(Boolean)));
}
function labelTokens(value?: string) {
  const raw = String(value || '').trim();
  if (!raw) return [];
  const separator = raw.includes('__') ? /__+/ : /[、,，]/;
  return raw
    .split(separator)
    .map((token) => token.trim().replace(/^@/, ''))
    .filter(Boolean);
}
function memberForToken(token: string, directory: GroupMember[]) {
  const username = normalizeUsername(token);
  const displayName = normalizeDisplayName(token);
  return directory.find(
    (member) =>
      normalizeUsername(member.username) === username ||
      String(member.mm_uid || '').trim() === token.trim() ||
      normalizeDisplayName(member.display_name) === displayName,
  );
}
export function resolveGroupChannelIdentity({
  channelName,
  memberUsernames = [],
  directory,
  currentUsername,
}: {
  channelName?: string;
  memberUsernames?: string[];
  directory: GroupMember[];
  currentUsername?: string;
}) {
  const rawName = String(channelName || '').trim();
  const tokens = labelTokens(rawName);
  const tokenMembers = tokens.map((token) => memberForToken(token, directory));
  const inferredUsernames = tokenMembers.map((member) => member?.username || '').filter(Boolean);
  const usernames = uniqueUsernames([...memberUsernames, ...inferredUsernames]);
  const isGeneratedMemberList =
    rawName.includes('__') || (tokens.length > 1 && tokenMembers.every(Boolean));
  if (!isGeneratedMemberList || !usernames.length) {
    return {name: rawName, memberUsernames: usernames};
  }
  const current = normalizeUsername(currentUsername);
  const names = usernames
    .filter((username) => username !== current)
    .map((username) => {
      const member = directory.find((item) => normalizeUsername(item.username) === username);
      return String(member?.display_name || member?.username || username).trim();
    })
    .filter(Boolean);
  return {
    name: names.length ? names.join('、') : rawName,
    memberUsernames: usernames,
  };
}
export function inferGroupMembers({
  remoteMembers = [],
  channelName,
  channelMemberUsernames = [],
  posts = [],
  directory,
  currentUser,
}: {
  remoteMembers?: GroupMember[];
  channelName?: string;
  channelMemberUsernames?: string[];
  posts?: GroupPost[];
  directory: GroupMember[];
  currentUser?: GroupMember;
}): GroupMember[] {
  const uniqueMembers = (members: GroupMember[]) => {
    const seen = new Set<string>();
    return members.filter((member) => {
      const username = normalizeUsername(member.username);
      if (!username || seen.has(username)) return false;
      seen.add(username);
      return true;
    });
  };
  if (remoteMembers.length) return uniqueMembers(remoteMembers);
  const identity = resolveGroupChannelIdentity({
    channelName,
    memberUsernames: channelMemberUsernames,
    directory,
    currentUsername: currentUser?.username,
  });
  const usernames = uniqueUsernames([
    ...identity.memberUsernames,
    ...posts.map((post) => post.whoUsername || ''),
  ]);
  const current = normalizeUsername(currentUser?.username);
  const hasOtherMember = usernames.some((username) => username !== current);
  if (!hasOtherMember) return [];
  const byUsername = new Map(
    [...directory, ...(currentUser ? [currentUser] : [])]
      .map((member) => [normalizeUsername(member.username), member] as const)
      .filter(([username]) => !!username),
  );
  if (current) usernames.push(current);
  return uniqueMembers(
    uniqueUsernames(usernames).map((username) => {
      const member = byUsername.get(username);
      return member || {username, display_name: username, is_self: username === current};
    }),
  );
}
