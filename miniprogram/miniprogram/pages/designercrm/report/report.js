'use strict';

const api = require('../api');
const buildingTypes = ['新建', '翻建', '改造', '装修'];
const limits = { name: 200, phone: 80, wechat: 80, address: 500, buildingArea: 24, buildingType: 2, expectedBuildTime: 100, remark: 2000 };

function formValues(customer = {}) {
  const values = {};
  for (const key of Object.keys(limits)) values[key] = String(customer[key] == null ? '' : customer[key]).trim();
  return values;
}

function validate(values) {
  if (!values.name) return '请填写客户姓名';
  if (Object.keys(limits).some(key => values[key].length > limits[key])) return '有内容超过长度限制，请检查后提交';
  const phone = values.phone.replace(/[\s()（）-]/g, '').replace(/^(?:\+86|0086)/, '');
  if (!/^(?:1[3-9]\d{9}|0\d{9,11})$/.test(phone)) return '请填写有效的手机号或带区号的固定电话';
  if (!values.address) return '请填写详细镇村地址';
  const area = Number(values.buildingArea);
  if (!/^\d+(?:\.\d{0,2}0*)?$/.test(values.buildingArea) || area <= 0 || area > 1000000) {
    return '建房面积需大于 0、不超过 100 万平方米，最多两位小数';
  }
  if (!buildingTypes.includes(values.buildingType)) return '请选择建房需求';
  if (!values.expectedBuildTime) return '请填写预计建房时间';
  values.phone = phone;
  values.buildingArea = area;
  return '';
}

function validID(id) {
  return typeof id === 'string' && id.length > 0 && id.length <= 128 && id !== '.' && id !== '..' && !/[/\\%;\r\n]/.test(id);
}

Page({
  data: { editing: false, review:false, reviewPhone:'', reason:'', remarkOpen:false, form: formValues(), buildingTypes, state: 'loading', error: '' },

  onLoad(options = {}) {
    this.revision = 0;
    this.customerID = options.id;
    const editing = this.customerID !== undefined;
    this.setData({ editing });
    if (editing) wx.setNavigationBarTitle({ title: '修改报备资料' });
  },

  stop(state, error) {
    this.version = undefined;
    this.setData({ state, error, form: formValues(), review:false, reviewPhone:'', reason:'', remarkOpen:false });
  },

  current(revision) {
    if (this.revision !== revision) return false;
    if (this.account && this.account === wx.getStorageSync('token')) return true;
    this.stop('blocked', '登录已失效或账号已切换，请返回客户列表');
    return false;
  },

  onShow() { return this.reload(); },

  async reload() {
    if (this.data.state === 'unknown' || this.data.state === 'saved') return;
    const revision = ++this.revision;
    if (!this.account) this.account = wx.getStorageSync('token');
    if (!this.current(revision)) return;
    const { editing } = this.data;
    const id = this.customerID;
    if (editing && !validID(id)) return this.stop('blocked', '客户编号无效，请返回客户列表');
    this.setData({ state: 'loading', error: '' });
    try {
      const access = await api.access();
      if (!this.current(revision)) return;
      if (!access || access.allowed !== true) return this.stop('blocked', '仅已授权的设计师可管理客户');
      if (editing) {
        const detail = await api.detail(id);
        if (!this.current(revision)) return;
        const customer = detail && detail.customer;
        if (!customer || customer.id !== id || !Number.isSafeInteger(customer.version) || customer.version < 0) {
          return this.stop('blocked', '客户资料不完整，请返回详情核对');
        }
        if (customer.addedTimeSource !== 'manual') return this.stop('blocked', '仅可修改手动报备的客户资料');
        if (this.version === undefined || this.version !== customer.version) {
          const updated = this.version !== undefined;
          this.version = customer.version;
          this.setData({ form: formValues(customer), remarkOpen:!!customer.remark, error: updated ? '资料已有更新，请核对最新内容后重新填写' : '' });
        }
      }
      this.setData({ state: 'ready' });
    } catch (error) {
      if (!this.current(revision)) return;
      if ([401, 403, 404].includes(error.statusCode)) return this.stop('blocked', error.message || '请返回列表核对访问权限');
      this.stop('failed', '暂时无法加载报备资料，请稍后重试');
    }
  },

  onHide() {
    ++this.revision;
    if (this.data.state === 'saving') this.unconfirmed();
    else if (this.data.state === 'ready') this.setData({ state: 'loading' });
  },

  onUnload() { ++this.revision; },

  input(event) {
    const key = event.currentTarget.dataset.field;
    if (this.data.state !== 'ready' || !Object.prototype.hasOwnProperty.call(limits, key) || key === 'buildingType') return;
    this.setData({ ['form.' + key]: event.detail.value, error: '' });
  },

  chooseType(event) {
    const type = event.currentTarget.dataset.type;
    if (this.data.state === 'ready' && buildingTypes.includes(type)) this.setData({ 'form.buildingType': type, error: '' });
  },

  unconfirmed() {
    this.stop('unknown', this.data.editing
      ? '保存结果尚未确认，请返回客户详情核对后再操作。'
      : '报备结果尚未确认，请返回客户列表核对，避免重复报备。');
  },

  async submit() {
    if (this.data.state !== 'ready' || this.data.review || !this.current(this.revision)) return;
    const report = formValues(this.data.form);
    const message = validate(report);
    if (message) return this.setData({ error: message });
    const revision = ++this.revision;
    const { editing } = this.data;
    this.setData({ state: 'saving', error: '' });
    try {
      const saved = editing ? await api.editReport(this.customerID, this.version, report) : await api.report(report);
      if (!this.current(revision)) return;
      if (!saved || !validID(saved.id) || (editing && saved.id !== this.customerID)) return this.unconfirmed();
      this.stop('saved', editing ? '报备资料已保存' : '客户已报备');
      if (editing) this.back();
      else wx.redirectTo({ url: '/pages/designercrm/detail/detail?id=' + encodeURIComponent(saved.id) });
    } catch (error) {
      if (!this.current(revision)) return;
      const status = error.statusCode;
      if ([401, 403, 404].includes(status)) return this.stop('blocked', error.message || '请返回列表核对访问权限');
      if (status === 409 && editing) return this.stop('failed', error.message || '资料可能已更新，请刷新核对');
      if (status === 400 || status === 409 || status === 422) {
        const review = !editing && status === 409;
        this.setData({ state: 'ready', review, reviewChecked:false,
          reviewPhone: review ? report.phone.slice(0,3) + ' **** ' + report.phone.slice(-4) : '',
          error: error.message || '请核对报备资料后再提交' });
        if (review) wx.pageScrollTo?.({scrollTop:0, duration:0});
        return;
      }
      this.unconfirmed();
    }
  },

  toggleRemark() {
    if (this.data.state === 'ready') this.setData({ remarkOpen: !this.data.remarkOpen });
  },
  cancelReview() {
    if (!this.data.review || this.data.state !== 'ready' || !this.current(this.revision)) return;
    this.setData({ review:false, reviewPhone:'', reason:'', error:'' });
    wx.pageScrollTo?.({scrollTop:0, duration:0});
  },
  reasonInput(e) { if(this.data.state==='ready') this.setData({reason:e.detail.value,error:''}); },
  async submitReview() {
    if(!this.data.review || this.data.editing || this.data.state!=='ready' || !this.current(this.revision)) return;
    const report=formValues(this.data.form), reason=this.data.reason.trim();
    const message=validate(report);
    if(message || !reason) return this.setData({reviewChecked:true,error:message || '请说明需要核实的原因'});
    const revision=++this.revision;
    this.setData({state:'saving',reviewChecked:true,error:''});
    try {
      const result=await api.requestReview(report,reason);
      if(!this.current(revision)) return;
      if(!result?.id) return this.unconfirmed();
      this.stop('saved','已提交核实申请 #'+result.id+'，请在我的申请中查看结果。');
    } catch(e) {
      if(!this.current(revision)) return;
      if([401,403,404].includes(e.statusCode)) return this.stop('blocked','权限已变化，请返回核对');
      if([400,409,422].includes(e.statusCode)) return this.setData({state:'ready',error:'请核对资料或查看已有申请'});
      this.stop('unknown','结果未确认，请返回客户列表核对我的申请，避免重复提交。');
    }
  },

  back() {
    wx.navigateBack({ fail: () => wx.redirectTo({ url: '/pages/designercrm/customers/customers' }) });
  },
});
