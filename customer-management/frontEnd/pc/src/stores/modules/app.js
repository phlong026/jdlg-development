import Cookies from 'js-cookie'
const savedSidebar = Cookies.get('sidebarStatus')
/** @type {{ sidebar: { opened: boolean, withoutAnimation: boolean },
 * topbarRouters: import('@/router/menu').MenuRoute[], sidebarRouters: import('@/router/menu').Sidebar,
 * device?: string, busininessDesc?: string, showMenuIndex: number, currentMenuIndex: number }} */
const state = {
	sidebar: {
		opened: savedSidebar ? !!+savedSidebar : true,
		withoutAnimation: false,
	},
	topbarRouters: [],
	sidebarRouters: [],
	// isDark: useDark(),
	showMenuIndex: 0,
	currentMenuIndex: 0,
}

const actions = {
	/** @this {{app: typeof state}} */
	toggleSideBar() {
		this.app.sidebar.opened = !this.app.sidebar.opened
		this.app.sidebar.withoutAnimation = false
		if (this.app.sidebar.opened) {
			Cookies.set('sidebarStatus', 1)
		} else {
			Cookies.set('sidebarStatus', 0)
		}
	},
	/** @this {{app: typeof state}} @param {{withoutAnimation: boolean}} options */
	closeSideBar({ withoutAnimation }) {
		Cookies.set('sidebarStatus', 0)
		this.app.sidebar.opened = false
		this.app.sidebar.withoutAnimation = withoutAnimation
	},
	/** @this {{app: typeof state}} @param {string} busininessDesc */
	setBusininessDesc(busininessDesc) {
		this.app.busininessDesc = busininessDesc
	},
}

export default {
	state,
	actions,
}
