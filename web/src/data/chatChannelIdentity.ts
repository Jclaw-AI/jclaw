export type ChatPeerStatus = 'active' | 'inactive' | 'service' | 'cross_company';
export function isReadOnlyChatPeer(status: ChatPeerStatus | undefined): boolean {
  return status === 'inactive' || status === 'cross_company';
}
export function isActiveChatContact(member: any): boolean {
  const status = clean(member?.status || member?.employment_status).toLowerCase();
  return (
    member?.active !== false &&
    status !== 'inactive' &&
    status !== 'disabled' &&
    status !== 'departed'
  );
}
export function assertChatPeerCanReceive(status: ChatPeerStatus | undefined): void {
  if (isReadOnlyChatPeer(status)) throw new Error('read-only chat peer: ' + status);
}
export type ChannelPeer = {
  username: string;
  displayName: string;
  status: ChatPeerStatus;
  active: boolean;
};
function clean(value: unknown) {
  return String(value || '').trim();
}
function normalizedUsername(value: unknown) {
  return clean(value).toLowerCase();
}
function peerStatus(value: unknown, active: unknown): ChatPeerStatus | undefined {
  const status = clean(value).toLowerCase();
  if (status === 'active' || status === 'inactive' || status === 'service') {
    return status;
  }
  if (typeof active === 'boolean') return active ? 'active' : 'inactive';
  return undefined;
}
export function resolveDirectChannelPeer(channel: any): ChannelPeer | undefined {
  const apiPeer = channel?.peer;
  if (apiPeer && typeof apiPeer === 'object') {
    const username = normalizedUsername(apiPeer.username);
    const base = peerStatus(apiPeer.status, apiPeer.active);
    const status = apiPeer.cross_company_read_only === true ? 'cross_company' : base;
    if (!username || !status || status === 'service') return undefined;
    return {
      username,
      displayName: clean(apiPeer.display_name) || username,
      status,
      active: status === 'active',
    };
  }
  return undefined;
}
export function markChannelCrossCompany(current: any, channelId: string): any {
  if (!current || !Array.isArray(current.channels)) return current;
  let hit = false;
  const channels = current.channels.map((c: any) => {
    if (c?.id !== channelId || c?.peerStatus === 'cross_company') return c;
    hit = true;
    return {...c, peerStatus: 'cross_company'};
  });
  return hit ? {...current, channels} : current;
}
