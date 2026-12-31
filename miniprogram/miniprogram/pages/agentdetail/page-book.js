'use strict';
const api = require('../../utils/agent-api');
const { generateRequestParams, paramsToHeaders } = require('../../utils/parameter');
const ORIGIN = 'https://api.jiadilingguang.com';
const PREFIX = '/api/v1/miniprogram/agent/runs/';
const running = new Set(['running', 'merging']);
const labels = {
    cover: '封面',
    intro: '设计说明',
    plan: '平面图',
    room: '空间效果',
    materials: '材料表',
    comparison: '对照页',
};
const coverRooms = ['客厅', '会客厅', '接待区', '客餐厅', '起居室', '会客与学习区', '书房', '主人房', '主卧'];
// A book opened from history may not have a live source. Never borrow images
// from a different task, a similarly named floor, or a newer live project.
function bookSource(book) {
    const stack = getCurrentPages();
    const parent = stack[stack.length - 2];
    const source = !book.archived && parent?.route === 'pages/agentdetail/agentdetail'
        ? parent.getBookPresentation?.(book.task_no) : null;
    const rows = new Map(source?.rows.map(row => [row.id, row]));
    const drawing = (page) => {
        const item = rows.get(page.target_id || '');
        return item && (page.kind === 'room' ? item.kind === 'room_render'
            : (page.kind === 'plan' || page.kind === 'comparison') && item.kind === 'color_plan') ? item : undefined;
    };
    const thumbnail = (page) => {
        const url = drawing(page)?.thumbnail;
        return url && url.startsWith('https://') && url.length <= 8192 ? url : '';
    };
    return { prompt: source?.prompt || '', drawing, thumbnail, fromChat: parent?.route === 'pages/agentdetail/agentdetail' };
}
function describeBook(book, selected) {
    const { prompt, drawing, thumbnail, fromChat } = bookSource(book);
    const floorCount = (pages) => {
        const floors = new Set(pages.map(page => drawing(page)?.floor));
        return floors.size === pages.length && !floors.has(undefined) && !floors.has('') && floors.size <= 10
            ? '一二三四五六七八九十'[floors.size - 1] + '层' : '';
    };
    const groups = [];
    const pad = (n) => String(n).padStart(2, '0');
    for (const page of book.pages) {
        const key = page.kind === 'room' ? 'room-' + (page.target_id?.split('R')[0] || page.number)
            : page.kind === 'intro' ? 'cover' : page.kind;
        const last = groups[groups.length - 1];
        if (last?.key === key)
            last.pages.push(page);
        else
            groups.push({ key, pages: [page] });
    }
    // Bound the additional thumbnail data sent across the mini program bridge.
    let remaining = 192000;
    const chapters = groups.map(({ pages }) => {
        const first = pages[0], last = pages[pages.length - 1], number = first.number;
        const kind = first.kind, range = pad(number) + (first === last ? '' : ' – ' + pad(last.number));
        let title = labels[kind], hint = first.title;
        if (kind === 'cover') {
            title = pages.length > 1 ? '封面与设计说明' : '封面';
            hint = '开篇';
        }
        else if (kind === 'plan') {
            title = (floorCount(pages) || pages.length + ' 张') + '彩平图';
            hint = '平面布局';
        }
        else if (kind === 'room') {
            const parts = first.title.split('·');
            title = drawing(first)?.floor || (parts.length > 1 ? parts[0].trim() : first.title);
            const spaces = new Map(pages.map(page => [page.target_id?.split('V')[0] || page.number,
                drawing(page)?.room || page.title.split('·').pop()?.trim()]));
            const names = Array.from(spaces.values()).slice(0, 3);
            hint = names.join('、') + (spaces.size > 3 ? '等 ' + spaces.size + ' 个空间' : '');
        }
        else if (kind === 'materials') {
            title = '材料清单';
            hint = first.title === title ? '全屋用材' : first.title;
        }
        const feature = pages.find(page => coverRooms.includes(drawing(page)?.room || '') && thumbnail(page));
        const image = feature ? thumbnail(feature) : pages.map(thumbnail).find(Boolean) || '';
        const photo = image.length <= remaining ? image : '';
        remaining -= photo.length;
        return { number, kind, title, hint, range, thumbnail: photo };
    });
    const cover = chapters.find(chapter => chapter.kind === 'room' && chapter.thumbnail) || chapters.find(chapter => chapter.thumbnail);
    const layouts = book.pages.filter(page => page.kind === 'plan');
    const plans = layouts.length;
    const roomPages = book.pages.filter(page => page.kind === 'room');
    const rooms = roomPages.length;
    const spaces = new Set(roomPages.map(page => page.target_id?.split('V')[0] || page.number)).size;
    const parts = [plans && plans + ' 张彩平', rooms && rooms + ' 张空间效果图',
        book.pages.some(page => page.kind === 'materials') && '材料清单'].filter(Boolean);
    const gap = book.pages.find(page => page.status !== 'passed');
    const contiguous = book.done > 0 && book.pages.slice(0, book.done).every(page => page.status === 'passed');
    const summary = plans && rooms && book.pages.indexOf(layouts[plans - 1]) < book.pages.findIndex(page => page.kind === 'room')
        ? '我会先放' + (floorCount(layouts) || ' ' + plans + ' 张') + '彩平，再按楼层排好 ' + spaces + ' 个空间的效果图'
            + (book.pages[book.pages.length - 1].kind === 'materials' ? '，最后附上材料清单。' : '。')
        : parts.length ? '方案册将收录 ' + parts.join('、') + '。' : '目录已整理好，确认后将按页生成方案册。';
    return {
        chapters, prompt, fromChat, coverThumbnail: cover?.thumbnail || '', selectedThumbnail: thumbnail(selected),
        outlineSummary: summary, retainedLabel: '已暂停' + (book.done ? ' · 已保留' + (contiguous ? '前' : '') + ' ' + book.done + ' 页' : ''),
        runningNote: contiguous && book.done > 1 && book.done <= 10
            ? '前' + '一两三四五六七八九十'[book.done - 1] + '页已完成，离开后会继续生成。'
            : (book.done ? '已完成 ' + book.done + ' 页，' : '') + '离开后会继续生成。',
        resumeLabel: gap && !book.pages.some(page => page.status === 'running') ? '从第 ' + gap.number + ' 页继续' : '从断点继续',
    };
}
function identity() {
    const token = String(wx.getStorageSync('token') || ''), profile = wx.getStorageSync('userInfo') || {}, id = Number(profile.id);
    return token && Number.isSafeInteger(id) && id > 0 && (!profile.token || profile.token === token)
        ? { token, id }
        : null;
}
function headers(session, path) {
    return paramsToHeaders(generateRequestParams(session.token, {}, path, String(wx.getStorageSync('device_fingerprint') || '')));
}
function release(path) {
    if (!path)
        return;
    try {
        wx.getFileSystemManager().unlink({ filePath: path, fail: () => console.warn('方案册临时文件未能即时清理') });
    }
    catch (_) {
        console.warn('方案册临时文件未能即时清理');
    }
}
function requestError(error) {
    return typeof error === 'object' && error !== null ? error : {};
}
function message(cause) {
    const error = requestError(cause);
    if (error?.statusCode === 409)
        return '方案册已有新进度，正在刷新。';
    if (error?.statusCode === 401)
        return '登录已失效，请重新打开任务。';
    return String(error?.message || '暂时无法操作方案册，请稍后重试。');
}
Page({
    data: {
        loading: true,
        busy: false,
        authOpen: false,
        outlineOpen: false,
        outlineDetailed: false,
        outlineReading: false,
        chapters: [],
        prompt: '',
        coverThumbnail: '',
        selectedThumbnail: '',
        outlineSummary: '',
        fromChat: false,
        retainedLabel: '',
        runningNote: '',
        resumeLabel: '',
        scrollTo: '',
        archived: false,
        reviewNote: '',
        error: '',
        message: '',
        book: null,
        title: '',
        revision: 0,
        status: '',
        current: 0,
        done: 0,
        total: 0,
        pages: [],
        selected: null,
        selectedNumber: 0,
        preview: '',
        previewGeneration: 0,
        previewLoading: false,
        previewError: '',
        editorOpen: false,
        editSection: -1,
        editTitle: '',
        editText: '',
        kindLabel: '',
        progressText: '',
    },
    onLoad(options) {
        this._gone = false;
        this._visible = true;
        // The profile gate reuses this page instance when switching accounts or tasks.
        this._serial = (this._serial || 0) + 1;
        this._writing = false;
        this._previewRequest = (this._previewRequest || 0) + 1;
        this._account = identity();
        this._task = String(options?.task_no || options?.task || '');
        if (!this._account || !/^run_[0-9a-f]{32}$/.test(this._task)) {
            this.setData({ loading: false, error: this._account ? '任务编号无效。' : '请先登录。' });
            return;
        }
        return this.reload(true);
    },
    onShow() {
        const returning = !this._visible;
        this._visible = true;
        const next = identity();
        if (returning && next && next.id === this._account?.id && next.token !== this._account.token &&
            this.__accessActive && this.__accessUserID === next.id && this.__accessActiveToken === next.token) {
            // Verified renewal keeps the editor and its original revision. Suspend
            // writes until the new session has read this task at least once.
            this.resetRequests();
            this._account = next;
            this.setData({ book: null, busy: false, authOpen: false, preview: '', previewError: '', message: '' });
            return this.reload(true);
        }
        if (returning && this.data.book && this.current())
            void this.reload(false);
    },
    onHide() {
        this._visible = false;
        this.stopPolling();
        this.abortDownload();
    },
    onUnload() {
        this._gone = true;
        this._visible = false;
        this.resetRequests();
    },
    resetRequests() {
        this._serial++;
        this._writing = false;
        this._transfer = null;
        this.stopPolling();
        this.abortDownload();
        this._authRequest?.abort?.();
        this._pdf?.abort?.();
        this._authRequest = this._pdf = null;
        this._shownKey = '';
        release(this.data.preview);
        release(this._pdfFile);
        this._pdfFile = '';
    },
    current() {
        const now = identity();
        return !!now && !this._gone && now.token === this._account?.token && now.id === this._account?.id &&
            (!this.__accessLoaded || (this.__accessUserID === now.id && this.__accessActiveToken === now.token));
    },
    owns(account, task) {
        return account === this._account && task === this._task && this.current();
    },
    goBack() {
        if (getCurrentPages().length <= 1)
            return this.goHome();
        const account = this._account, task = this._task;
        wx.navigateBack({ delta: 1, fail: () => { if (this.owns(account, task))
                this.goHome(); } });
    },
    continueChat(event) {
        const action = event.currentTarget.dataset.action;
        if (!this._visible || !this.current() || this.data.busy || !this.data.fromChat || this.data.archived
            || this.data.status !== 'outline' || !['focus', 'attach', 'voice'].includes(action))
            return;
        const stack = getCurrentPages();
        const parent = stack[stack.length - 2];
        if (parent?.route !== 'pages/agentdetail/agentdetail')
            return;
        const cancel = parent.queueBookComposer?.(this._task, action);
        if (!cancel) {
            this.setData({ error: '当前对话暂时无法继续，请稍后重试。' });
            return;
        }
        const account = this._account, task = this._task;
        wx.navigateBack({ delta: 1, fail: () => {
                cancel();
                if (this.owns(account, task))
                    this.setData({ error: '暂时无法返回对话，请重试。' });
            } });
    },
    goHome() {
        const account = this._account, task = this._task;
        wx.switchTab({
            url: '/pages/index/index',
            fail: () => {
                if (this.owns(account, task))
                    wx.showToast({ title: '暂时无法返回首页，请重试', icon: 'none' });
            },
        });
    },
    stopPolling() {
        if (this._timer)
            clearTimeout(this._timer);
        this._timer = 0;
    },
    schedule() {
        this.stopPolling();
        const settling = this.data.status === 'paused' && this.data.pages.some((page) => page.status === 'running');
        if (this._visible && this.current() && (running.has(this.data.status) || settling)) {
            const account = this._account, task = this._task, serial = this._serial;
            this._timer = setTimeout(() => {
                if (this._visible && serial === this._serial && this.owns(account, task))
                    void this.reload(false);
            }, settling ? 3500 : 1800);
        }
    },
    async reload(showLoading = false) {
        if (!this.current() || this._writing || !/^run_[0-9a-f]{32}$/.test(this._task))
            return;
        const serial = ++this._serial, account = this._account, task = this._task;
        const active = () => serial === this._serial && this.owns(account, task);
        if (showLoading)
            this.setData({ loading: true, error: '' });
        try {
            const value = await api.getPageBook(task);
            if (!active() || value.task_no !== task || value.revision < this.data.revision)
                return;
            this.applyBook(value);
        }
        catch (error) {
            if (active())
                this.setData({ error: message(error) });
        }
        finally {
            if (active()) {
                this.setData({ loading: false });
                this.schedule();
            }
        }
    },
    applyBook(value) {
        const old = this.data.selectedNumber;
        const wanted = value.pages.find((page) => page.number === old) ||
            (value.status === 'running' && value.pages.find((page) => page.status === 'passed')) ||
            value.pages.find((page) => page.number === value.current) ||
            (value.status === 'paused' && value.pages.slice().reverse().find((page) => page.status === 'passed')) ||
            value.pages[0];
        const pages = value.pages.map((page) => ({
            ...page,
            kind_label: labels[page.kind] || '内页',
            state_label: page.status === 'passed'
                ? '已通过'
                : page.status === 'running'
                    ? '生成中'
                    : page.status === 'failed'
                        ? '需处理'
                        : '待生成',
        }));
        const selected = pages[wanted.number - 1];
        this.setData({
            ...describeBook(value, selected),
            book: value,
            title: value.title,
            revision: value.revision,
            status: value.status,
            current: value.current,
            done: value.done,
            total: value.total,
            archived: value.archived === true,
            reviewNote: String(value.review_note || ''),
            pages,
            selected,
            selectedNumber: selected.number,
            kindLabel: labels[selected.kind] || '内页',
            progressText: value.done + '/' + value.total + '页',
            error: value.error || '',
            message: '',
        });
        this.loadPreview();
    },
    selectPage(event) {
        const number = Number(event.currentTarget.dataset.page), selected = this.data.pages.find((page) => page.number === number);
        if (!selected || this.data.busy || !this.data.book || !this.current())
            return;
        if (this.data.outlineOpen) {
            this.setData({ outlineOpen: false, outlineReading: this.data.status === 'outline', scrollTo: 'bookTop' });
        }
        if (selected.number === this.data.selectedNumber)
            return;
        this.closeEditor();
        this.setData({
            selected,
            selectedThumbnail: bookSource(this.data.book).thumbnail(selected),
            selectedNumber: number,
            kindLabel: labels[selected.kind] || '内页',
            previewError: '',
        });
        this.loadPreview();
    },
    previousPage() {
        this.selectPage({ currentTarget: { dataset: { page: this.data.selectedNumber - 1 } } });
    },
    nextPage() {
        this.selectPage({ currentTarget: { dataset: { page: this.data.selectedNumber + 1 } } });
    },
    openOutline() {
        this.setData({ outlineOpen: true, outlineDetailed: false });
    },
    openPageList() {
        this.setData({ outlineOpen: true, outlineDetailed: true });
    },
    showOverview() {
        this.setData({ outlineReading: false });
    },
    showDetails() {
        this.setData({ scrollTo: 'bookDetails' });
    },
    showReader() {
        this.setData({ scrollTo: 'bookTop' });
    },
    resetScrollTarget() {
        if (this.data.scrollTo)
            this.setData({ scrollTo: '' });
    },
    closeOutline() {
        this.setData({ outlineOpen: false });
    },
    selectOutline(event) {
        this.selectPage(event);
    },
    abortDownload() {
        this._previewRequest++;
        if (this._download?.abort)
            this._download.abort();
        this._download = null;
        this._previewKey = '';
        this.setData({ previewLoading: false });
    },
    releaseDetached(file) {
        if (file !== this._pdfFile && file !== this.data.preview)
            release(file);
    },
    loadPreview() {
        const page = this.data.selected;
        if (!this._visible || !this.data.book || !page || page.status !== 'passed' || page.version < 1 || !this.current()) {
            this.abortDownload();
            release(this.data.preview);
            this.setData({ preview: '', previewLoading: false, previewError: '' });
            return;
        }
        const key = page.number + ':' + page.version;
        if (this._previewKey === key || (this.data.preview && this._shownKey === key))
            return;
        this.abortDownload();
        release(this.data.preview);
        this.setData({ preview: '', previewLoading: true, previewError: '' });
        const path = PREFIX + this._task + '/page-book/pages/' + page.number + '?version=' + page.version, request = this._previewRequest, account = this._account, task = this._task;
        const active = () => request === this._previewRequest && this._previewKey === key && this.owns(account, task);
        this._previewKey = key;
        this._download = wx.downloadFile({
            url: ORIGIN + path,
            header: headers(account, path),
            timeout: 45000,
            success: (response) => {
                // Polling updates the outline independently of the in-flight image.
                if (!active()) {
                    this.releaseDetached(response.tempFilePath);
                    return;
                }
                if (response.statusCode !== 200 || !response.tempFilePath) {
                    this.releaseDetached(response.tempFilePath);
                    this.previewFailed();
                    return;
                }
                this._download = null;
                this._shownKey = key;
                this.setData({ previewGeneration: request, preview: response.tempFilePath, previewLoading: false, previewError: '' });
            },
            fail: () => {
                if (active())
                    this.previewFailed();
            },
        });
    },
    previewFailed(event) {
        if (event && (!this.current() || !this.data.preview || Number(event.currentTarget.dataset.request) !== this.data.previewGeneration))
            return;
        this._download = null;
        this._previewKey = '';
        this._shownKey = '';
        release(this.data.preview);
        this.setData({ preview: '', previewLoading: false, previewError: '本页预览暂时无法读取，点此重试' });
    },
    showPreview() {
        if (this._visible && this.current() && this.data.preview)
            wx.previewImage({ current: this.data.preview, urls: [this.data.preview] });
    },
    openEditor(event) {
        const index = Number(event.currentTarget.dataset.section), section = this.data.selected?.sections?.find((item) => item.index === index);
        if (!section ||
            !this.data.selected ||
            this.data.archived ||
            this.data.selected.locked ||
            this.data.busy ||
            running.has(this.data.status))
            return;
        this._editRevision = this.data.revision;
        this.setData({
            scrollTo: 'bookTop',
            editorOpen: true,
            editSection: index,
            editTitle: section.title,
            editText: section.content,
            error: '',
        });
    },
    editText(event) {
        this.setData({ editText: String(event.detail.value || '') });
    },
    closeEditor() {
        if (!this.data.busy)
            this.setData({ editorOpen: false, editSection: -1, editTitle: '', editText: '' });
    },
    saveEdit() {
        if (!this.data.editorOpen || this.data.busy)
            return;
        if (this._editRevision !== this.data.revision) {
            this.setData({ error: '方案册已有新进度。请保留当前修改，关闭后重新核对最新版本。' });
            return;
        }
        const text = this.data.editText.trim();
        if (this.data.archived)
            return;
        if (running.has(this.data.status)) {
            this.setData({ error: '请先暂停生成，再修改本页。' });
            return;
        }
        if (!text) {
            this.setData({ error: '本页说明不能为空。' });
            return;
        }
        return this.mutate({
            action: 'edit',
            revision: this.data.revision,
            page: this.data.selectedNumber,
            section: this.data.editSection,
            text,
        }, true);
    },
    startBook() {
        if (this.data.archived || this.data.status !== 'outline')
            return;
        return this.mutate({ action: 'start', revision: this.data.revision });
    },
    pauseBook() {
        if (this.data.archived)
            return;
        return this.mutate({ action: 'pause', revision: this.data.revision });
    },
    resumeBook() {
        if (this.data.archived)
            return;
        return this.mutate({ action: 'resume', revision: this.data.revision });
    },
    retryPage() {
        if (this.data.archived ||
            running.has(this.data.status) ||
            !this.data.selected ||
            this.data.selected.locked ||
            !['passed', 'failed'].includes(this.data.selected.status))
            return;
        return this.mutate({ action: 'retry', revision: this.data.revision, page: this.data.selectedNumber });
    },
    toggleLock() {
        if (this.data.archived || this.data.status === 'merging' || this.data.selected?.status !== 'passed')
            return;
        return this.mutate({
            action: this.data.selected?.locked ? 'unlock' : 'lock',
            revision: this.data.revision,
            page: this.data.selectedNumber,
        });
    },
    finishBook() {
        if (this.data.archived ||
            (this.data.status !== 'ready' && !(this.data.status === 'failed' && this.data.done === this.data.total)))
            return;
        return this.mutate({ action: 'finish', revision: this.data.revision }, false, true);
    },
    async mutate(input, close = false, openPDF = false) {
        if (!this._visible || !this.data.book || this.data.busy || !this.current())
            return;
        let handingOff = false, refresh = false;
        this.stopPolling();
        const serial = ++this._serial, account = this._account, task = this._task;
        const active = () => serial === this._serial && this.owns(account, task);
        this._writing = true;
        this.setData({ busy: true, error: '', message: '' });
        try {
            const value = await api.updatePageBook(task, input);
            if (!active())
                return;
            if (value.task_no !== task || value.revision < this.data.revision) {
                refresh = true;
                return;
            }
            if (close)
                this.setData({ editorOpen: false, editSection: -1, editTitle: '', editText: '' });
            this.applyBook(value);
            if (openPDF && value.status === 'completed') {
                handingOff = true;
                this.setData({ busy: false });
                return this.openPDF();
            }
            this.setData({ message: input.action === 'edit' ? '本页文字已保存，等待重新排版。' : '状态已更新。' });
        }
        catch (error) {
            if (active()) {
                this.setData({ error: message(error) });
                refresh = requestError(error).statusCode === 409;
            }
        }
        finally {
            if (active())
                this._writing = false;
            if (active() && !handingOff) {
                this.setData({ busy: false });
                if (refresh)
                    void this.reload(false);
                else
                    this.schedule();
            }
        }
    },
    ownsPDF(transfer) {
        return !!transfer && transfer === this._transfer && this.owns(transfer.account, transfer.task);
    },
    async downloadAccess(transfer, code = '') {
        if (!this.ownsPDF(transfer))
            return false;
        const account = transfer.account, path = '/api/v1/miniprogram/user/ai/' + (code ? 'wecom/verify-phone' : 'download-config'), body = code ? { code, ticket: transfer.ticket } : {};
        const config = await new Promise((resolve, reject) => {
            this._authRequest = wx.request({
                url: ORIGIN + path,
                method: code ? 'POST' : 'GET',
                data: body,
                header: {
                    ...paramsToHeaders(generateRequestParams(account.token, body, path, String(wx.getStorageSync('device_fingerprint') || ''))),
                    'Content-Type': 'application/json',
                },
                timeout: 15000,
                success: (response) => response.statusCode === 200 && response.data?.code === 0
                    ? resolve(response.data.data || {})
                    : reject(Object.assign(new Error('下载权限校验未通过。'), { statusCode: response.statusCode })),
                fail: () => reject(new Error('网络不可用，未能校验下载权限。')),
            });
        });
        if (!this.ownsPDF(transfer))
            return false;
        this._authRequest = null;
        if (config.enterprise_wechat_verified === true && String(config.enterprise_wechat_contact || '').trim()) {
            transfer.ticket = '';
            this.setData({ authOpen: false });
            return true;
        }
        transfer.ticket = String(config.enterprise_wechat_bind_ticket || '');
        if (!transfer.ticket)
            throw new Error('当前账号暂时无法验证下载权限。');
        this.setData({ authOpen: true, busy: false, message: '', error: '' });
        return false;
    },
    async authorizePhone(event) {
        const transfer = this._transfer;
        if (!this._visible || this.data.busy || !this.data.authOpen || !this.ownsPDF(transfer) || !transfer.ticket)
            return;
        const code = String(event.detail?.code || '').trim();
        if (!code || code.length > 1024) {
            this.setData({ error: '手机号未授权，未下载 PDF。' });
            return;
        }
        this.setData({ busy: true, error: '' });
        return this.requestPDF(transfer, code);
    },
    dismissAuth() {
        if (!this.data.busy) {
            this._transfer = null;
            this.setData({ authOpen: false, error: '' });
        }
    },
    async openPDF() {
        if (!this._visible || !this.data.book || !this.current() || this.data.busy)
            return;
        const previous = this.data.status === 'failed';
        const revision = previous ? this.data.book?.previous_revision : this.data.revision;
        if ((!previous && this.data.status !== 'completed') ||
            typeof revision !== 'number' ||
            !Number.isSafeInteger(revision) ||
            revision < 1 ||
            (previous && revision >= this.data.revision))
            return;
        const transfer = { account: this._account, task: this._task, revision, previous };
        this._transfer = transfer;
        this.setData({ busy: true, error: '', message: '正在校验完整 PDF 的下载权限…' });
        return this.requestPDF(transfer);
    },
    async requestPDF(transfer, code = '') {
        try {
            if (await this.downloadAccess(transfer, code) && this.ownsPDF(transfer))
                this.downloadPDF(transfer);
        }
        catch (error) {
            if (!this.ownsPDF(transfer))
                return;
            this._authRequest = null;
            this.setData({ busy: false, error: message(error), message: '' });
        }
    },
    downloadPDF(transfer) {
        if (!this.ownsPDF(transfer) || !transfer.revision)
            return;
        const { account, task, revision, previous } = transfer;
        const path = PREFIX + task + '/page-book/pdf?revision=' + revision;
        this.setData({ busy: true, error: '', message: '正在打开完整 PDF…' });
        this._pdf = wx.downloadFile({
            url: ORIGIN + path,
            header: headers(account, path),
            timeout: 120000,
            success: (response) => {
                const file = response.tempFilePath;
                if (!this.ownsPDF(transfer)) {
                    this.releaseDetached(file);
                    return;
                }
                const fail = () => {
                    if (transfer !== this._transfer)
                        return;
                    if (this._pdfFile === file)
                        this._pdfFile = '';
                    this.releaseDetached(file);
                    if (this.ownsPDF(transfer))
                        this.setData({ busy: false, error: 'PDF 文件校验未通过，请重新合并。', message: '' });
                };
                if (response.statusCode !== 200 || !file) {
                    fail();
                    return;
                }
                if (this._pdfFile && this._pdfFile !== file)
                    release(this._pdfFile);
                this._pdfFile = file;
                try {
                    wx.getFileSystemManager().readFile({
                        filePath: file,
                        position: 0,
                        length: 5,
                        success: (result) => {
                            if (!this.ownsPDF(transfer) ||
                                typeof result.data === 'string' ||
                                new Uint8Array(result.data).join(',') !== '37,80,68,70,45') {
                                fail();
                                return;
                            }
                            wx.openDocument({
                                filePath: file,
                                fileType: 'pdf',
                                showMenu: true,
                                success: () => {
                                    if (this.ownsPDF(transfer))
                                        this.setData({
                                            busy: false,
                                            message: previous
                                                ? '已打开上次通过校验的 PDF，本次改稿仍需处理。'
                                                : '完整 PDF 已生成。',
                                        });
                                },
                                fail,
                            });
                        },
                        fail,
                    });
                }
                catch (_) {
                    fail();
                }
            },
            fail: () => {
                if (this.ownsPDF(transfer))
                    this.setData({ busy: false, error: '完整 PDF 暂时无法下载。', message: '' });
            },
        });
    },
});
