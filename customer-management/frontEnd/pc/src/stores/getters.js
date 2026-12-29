/** @typedef {{app: typeof import('./modules/app').default.state, user: typeof import('./modules/user').default.state}} StoreState */
const getters = {
  /** @param {StoreState} state */
  sidebar: (state) => state.app.sidebar,
  /** @param {StoreState} state */
  avatar: (state) => state.user.avatar,
  /** @param {StoreState} state */
  name: (state) => state.user.name,
  /** @param {StoreState} state */
  sidebarRouters: (state) => state.app.sidebarRouters,
}
export default getters
