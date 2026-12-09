export type ForwardPerson = {
  username: string;
  display_name?: string;
  email?: string;
  is_self?: boolean;
};
function normalizeForwardSearch(value: unknown): string {
  const raw = value == null ? '' : String(value);
  return (typeof raw.normalize === 'function' ? raw.normalize('NFKC') : raw).trim().toLowerCase();
}
export function buildForwardPeople(
  contacts: ForwardPerson[],
  search: string,
  limit = 40,
): ForwardPerson[] {
  const seen = new Set<string>();
  const people = contacts.filter((person) => {
    if (person.is_self || !person.username) return false;
    const key = normalizeForwardSearch(person.username);
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
  const needle = normalizeForwardSearch(search);
  if (!needle) return people.slice(0, limit);
  return people
    .filter((person) =>
      normalizeForwardSearch(
        `${person.display_name || ''} ${person.username} ${person.email || ''}`,
      ).includes(needle),
    )
    .slice(0, limit);
}
