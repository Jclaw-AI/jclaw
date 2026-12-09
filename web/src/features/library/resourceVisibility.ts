import type {ResItem, Visibility} from '../../data/more';
export type ResourceVisibilityChoice = Visibility | 'owner_ceo';
type ResourceACL = NonNullable<ResItem['acl']>;
export function resourceVisibilityChoice(
  resource?: Pick<ResItem, 'visibility' | 'acl'>,
): ResourceVisibilityChoice {
  const acl = resource?.acl;
  const roles = Array.isArray(acl?.roles)
    ? acl.roles.map((role) => String(role).trim().toLowerCase()).filter(Boolean)
    : [];
  const hasOtherGrants =
    [acl?.users, acl?.groups, acl?.projects].some(
      (values) => Array.isArray(values) && values.length > 0,
    ) || acl?.public === true;
  if (
    resource?.visibility === 'private' &&
    roles.length > 0 &&
    roles.every((role) => role === 'ceo') &&
    !hasOtherGrants
  ) {
    return 'owner_ceo';
  }
  return resource?.visibility || 'private';
}
export function resourceVisibilityAccess(
  choice: ResourceVisibilityChoice,
  sharedWith: string[] = [],
  preservedAcl?: ResourceACL,
): {
  visibility: Visibility;
  acl: ResourceACL;
} {
  if (choice === 'owner_ceo') {
    return {visibility: 'private', acl: {roles: ['ceo']}};
  }
  if (choice === 'team') {
    return {visibility: 'team', acl: {...preservedAcl, users: sharedWith}};
  }
  return {visibility: choice, acl: {...preservedAcl}};
}
