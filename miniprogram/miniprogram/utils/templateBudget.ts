import { normalizeCosUrl } from './asset';
import { EstimateInput, estimateTotalCost, validEstimateOptions } from './buildingEstimate';
import { captureConsultationAccount, requestConsultationData } from './consultation-navigation';

type Master = Omit<EstimateInput, 'foundationType' | 'structureType' | 'province' | 'city'> & {
  id: string; name: string; floorCount: number; catalogPrice?: number;
};
type PublishedReference = { version: number; master: Master; rates: Record<string, number> };
type TemplateSource = { templateId: number; title: string; image: string; imageIndex: number };
export type TemplateBudgetContext = TemplateSource & { reference: PublishedReference };
export type TemplateConsultation = {
  context: TemplateSource & { reference?: PublishedReference };
  input?: EstimateInput;
};
type PublicTemplate = {
  id?: number | string; name?: string; preview_url?: string; thumbnail?: string;
  images?: unknown; budget_reference?: unknown;
};

function validAmount(n: number, max = 100000) {
  return Number.isFinite(n) && n > 0 && n <= max && Number(n.toFixed(2)) === n;
}

export function isTemplateEstimateInput(value: unknown): value is EstimateInput {
  const v = value as EstimateInput;
  return !!v && validAmount(v.footprintArea) && validAmount(v.buildingArea) && v.buildingArea >= v.footprintArea
    && Number.isInteger(v.floorCount) && Number(v.floorCount) >= 1 && Number(v.floorCount) <= 20
    && v.foundationType === '桩基础' && v.structureType === '框架结构'
    && [v.roofType, v.basementType, v.facadeStyle, v.windowStandard].every(item => typeof item === 'string')
    && [v.province, v.city].every(item => item === undefined || (typeof item === 'string' && item.length <= 40))
    && validEstimateOptions(v);
}

function masterInput(m: Master): EstimateInput {
  return {
    floorCount: m.floorCount, footprintArea: m.footprintArea, buildingArea: m.buildingArea,
    foundationType: '桩基础', structureType: '框架结构', basementType: m.basementType,
    roofType: m.roofType, facadeStyle: m.facadeStyle, windowStandard: m.windowStandard,
  };
}

export function referenceInput(context: TemplateBudgetContext) {
  return masterInput(context.reference.master);
}

function isPublishedReference(value: unknown): value is PublishedReference {
  const ref = value as PublishedReference;
  const m = ref?.master;
  return !!m && Number.isSafeInteger(ref.version) && ref.version > 0
    && typeof m.id === 'string' && !!m.id.trim() && typeof m.name === 'string' && !!m.name.trim()
    && isTemplateEstimateInput(masterInput(m)) && (m.catalogPrice === undefined || validAmount(m.catalogPrice, 1e9))
    && !!ref.rates && typeof ref.rates === 'object' && !Array.isArray(ref.rates)
    && Object.values(ref.rates).every(rate => validAmount(rate));
}

export function budgetBadge(value: unknown) {
  if (!isPublishedReference(value)) return null;
  const { master: m, rates } = value;
  const price = m.catalogPrice || estimateTotalCost(masterInput(m), rates).totalCost;
  if (price < 50) return null;
  return {
    amount: m.catalogPrice ? String(Number((price / 10000).toFixed(2))) : (price / 10000).toFixed(2),
    label: m.catalogPrice ? '图册价' : '参考价',
    hint: m.catalogPrice ? '精装交付' : '地上' + m.buildingArea + '㎡ · ' + m.basementType,
  };
}

function isSource(value: unknown): value is TemplateSource {
  const c = value as TemplateSource;
  return !!c && Number.isSafeInteger(c.templateId) && c.templateId > 0 && typeof c.title === 'string'
    && typeof c.image === 'string' && !!c.image.trim() && Number.isSafeInteger(c.imageIndex) && c.imageIndex >= 0;
}

export function isTemplateBudgetContext(value: unknown): value is TemplateBudgetContext {
  return isSource(value) && isPublishedReference((value as TemplateBudgetContext).reference);
}

// Keep legacy media in the same order as templateConsultationImages on the server.
export function templateImageURL(value: unknown): string {
  if (typeof value !== 'string') return '';
  const raw = value.trim();
  if (!raw || raw.startsWith('///') || raw.startsWith('?') || raw.startsWith('#') || raw.includes('\\')) return '';
  if (Array.from(raw).some(ch => !ch.trim() || ch.charCodeAt(0) < 32 || ch.charCodeAt(0) === 127)) return '';
  let url = raw.startsWith('//') ? 'https:' + raw : raw;
  const lower = url.toLowerCase();
  if (!lower.startsWith('https://') && !lower.startsWith('http://')) {
    if (url.split('/')[0].split('?')[0].includes(':')) return '';
    url = 'https://api.jiadilingguang.com' + (url.startsWith('/') ? '' : '/') + url;
  }
  const host = url.slice(url.indexOf('://') + 3).split('/')[0].split('?')[0].split('#')[0];
  if (!host || host.includes('@') || host.startsWith(':')) return '';
  return normalizeCosUrl(url);
}

export function templateGallery(detail: PublicTemplate): string[] {
  const first = templateImageURL(detail.preview_url) || templateImageURL(detail.thumbnail);
  let images = detail.images;
  if (typeof images === 'string' && images) {
    try { images = JSON.parse(images); }
    catch { console.warn('模板图片列表解析失败，使用封面'); }
  }
  const list = Array.isArray(images) ? images.map(img => typeof img === 'string' ? templateImageURL(img)
    : templateImageURL(img?.image) || templateImageURL(img?.url) || templateImageURL(img?.preview_url)) : [];
  return Array.from(new Set([first, ...list].filter(Boolean)));
}

export function templateSource(detail: PublicTemplate, imageIndex: number): TemplateConsultation['context'] | null {
  if (!detail) return null;
  const source = { templateId: Number(detail.id), title: String(detail.name || '模板方案'),
    imageIndex, image: templateGallery(detail)[imageIndex] };
  if (!isSource(source)) return null;
  return isPublishedReference(detail.budget_reference) ? { ...source, reference: detail.budget_reference } : source;
}

export function templateBudgetContext(detail: PublicTemplate, imageIndex: number): TemplateBudgetContext | null {
  const source = templateSource(detail, imageIndex);
  return isTemplateBudgetContext(source) ? source : null;
}

const saved = new Map<number, { owner: ReturnType<typeof captureConsultationAccount>; version: number; input: EstimateInput }>();
export function rememberTemplateEstimate(context: TemplateBudgetContext, input: EstimateInput) {
  if (!isTemplateBudgetContext(context) || !isTemplateEstimateInput(input)) return;
  saved.set(context.templateId, { owner: captureConsultationAccount(), version: context.reference.version, input: { ...input } });
}

export function savedTemplateEstimate(context: TemplateBudgetContext): EstimateInput | undefined {
  const last = saved.get(context.templateId);
  if (!last) return;
  if (!last.owner.current()) { saved.delete(context.templateId); return; }
  return last.version === context.reference.version ? { ...last.input } : undefined;
}

export function openTemplateReference(id: number, imageIndex = 0) {
  wx.navigateTo({ url: `/pages/aicost/reference?id=${id}&imageIndex=${imageIndex}`,
    fail: () => wx.showToast({ title: '参考价暂时无法打开', icon: 'none' }) });
}

// Login can finish between navigating from a public page and mounting the
// protected destination. Never hand a signed-in user's draft to another account.
function openWithSource(route: string, event: string, data: TemplateConsultation) {
  const owner = wx.getStorageSync('token') ? captureConsultationAccount() : null;
  wx.navigateTo({
    url: route + '?source=template_budget',
    success: ({ eventChannel }) => {
      eventChannel.once(event + 'Request', () => eventChannel.emit(event, !owner || owner.current() ? data : null));
    },
    fail: () => wx.showToast({ title: '页面打开失败，请重试', icon: 'none' }),
  });
}

export function adjustTemplateBudget(context: TemplateBudgetContext) {
  openWithSource('/pages/aicost/aicost', 'templateEstimate', { context });
}

export function consultTemplate(context: TemplateConsultation['context'], input?: EstimateInput, _location?: string) {
  openWithSource('/pages/customerservice/customerservice', 'templateConsultation', { context, input });
}

type Opener = { getOpenerEventChannel?: () => WechatMiniprogram.EventChannel };
export function receiveTemplateBudget(page: Opener, receive: (ctx: TemplateBudgetContext | null) => void) {
  return requestConsultationData<TemplateConsultation>(page.getOpenerEventChannel?.(), 'templateEstimateRequest',
    'templateEstimate', item => receive(isTemplateBudgetContext(item?.context) ? item.context : null));
}

export function receiveTemplateConsultation(page: Opener, receive: (data: TemplateConsultation | null) => void) {
  return requestConsultationData<TemplateConsultation>(page.getOpenerEventChannel?.(), 'templateConsultationRequest',
    'templateConsultation', item => {
      if (!item || !isSource(item.context) || (item.input !== undefined &&
        (!isTemplateBudgetContext(item.context) || !isTemplateEstimateInput(item.input)))) return receive(null);
      receive(item);
    });
}
