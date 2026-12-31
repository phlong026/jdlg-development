const ADMIN_HOME_WEBVIEW_URL = 'https://api.jiadilingguang.com/admin/';
Page({
    data: {
        webUrl: '', moved: false,
    },
    onLoad(options = {}) {
        const moved = options.target === 'customer-management';
        this.setData({ moved, webUrl: moved ? '' : ADMIN_HOME_WEBVIEW_URL });
    },
    goWorkbench() { wx.switchTab({ url: '/pages/my/my' }); },
    onShareAppMessage() {
        return {
            title: '后台管理',
            path: '/pages/adminlogin/adminlogin',
        };
    },
});
