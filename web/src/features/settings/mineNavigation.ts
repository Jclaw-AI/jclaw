export type MineDestination = 'tasks' | 'plan' | 'uploads' | 'feedback';
export type MineRoute = {
  nav: 'workdesk' | 'library' | 'mine';
  personalPlan?: true;
  libraryQuick?: 'mine';
  feedback?: true;
};
export const MINE_ROUTES: Record<MineDestination, MineRoute> = {
  tasks: {nav: 'workdesk', personalPlan: true},
  plan: {nav: 'workdesk', personalPlan: true},
  uploads: {nav: 'library', libraryQuick: 'mine'},
  feedback: {nav: 'mine', feedback: true},
};
export function mineRoute(destination: MineDestination): MineRoute {
  return MINE_ROUTES[destination];
}
