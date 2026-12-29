import { defineComponent } from 'vue'
import { formatDate, submitDialog } from './conversationDialogs'

/** @typedef {import('@/utils/http').Id} Id */
/** @typedef {import('./conversationApi').DateRange} DateRange */
/** @typedef {typeof import('./chat/api')} ConversationApi */

// 会话归属与分析类型独立。意向分析使用 3、4，底层会话仍按客户 1、客群 2 读取。
/** @satisfies {Record<string, {acceptType: 1 | 2, msgAuditType: import('./conversationApi').AuditType, yes: string, no: string}>} */
const scopes = {
  customer: { acceptType: 1, msgAuditType: 1, yes: '违规', no: '不违规' },
  group: { acceptType: 2, msgAuditType: 2, yes: '违规', no: '不违规' },
  customerIntent: { acceptType: 1, msgAuditType: 3, yes: '意向客户', no: '非意向客户' },
  groupIntent: { acceptType: 2, msgAuditType: 4, yes: '意向群友', no: '非意向群友' },
}

// 各路由保留自己的接口和表单，防止预审与意向分析互相调用。
/**
 * @param {keyof typeof scopes} scope
 * @param {ConversationApi} api
 * @param {{ aev: import('vue').Component, synch: import('vue').Component }} components
 */
export function createConversationPage(scope, api, components) {
  const { acceptType, msgAuditType, yes, no } = scopes[scope]
  return defineComponent({
    components,
    data() {
      return {
        activeName: 'first',
        /** @type {import('./conversationApi').Message[]} */
        list: [],
        /** @type {import('./conversationApi').Analysis[]} */
        aiList: [],
        /** @type {import('./conversationApi').Rule[]} */
        aiRuleList: [],
        /** @type {number | string} */
        total: 0,
        aiTotal: 0,
        aiRuleTotal: 0,
        /** @type {Id[]} */
        multipleSelection: [],
        latest: { messages: 0, analysis: 0, rules: 0 },
        pending: 0,
        savingRule: false,
        analyzing: false,
        loading: false,
        dialogVisible: false,
        dialogAiVisible: false,
        /** @type {Partial<import('./conversationApi').RuleDraft>} */
        form: {},
        /** @type {import('./conversationApi').ContactQuery & { time: DateRange | null }} */
        queryParm: {
          fromName: null,
          acceptName: null,
          time: null,
          acceptType,
          page: 1,
          size: 10,
        },
        /** @type {import('./conversationApi').AnalysisQuery & { time: DateRange | null }} */
        aiQueryParm: {
          warning: null,
          employeeName: null,
          customerName: null,
          // 保持两类入口首次请求的字段顺序。
          ...(acceptType === 1 ? { time: null, msgAuditType } : { msgAuditType, time: null }),
          page: 1,
          size: 10,
        },
        /** @type {import('./conversationApi').RuleQuery} */
        aiRuleParm: {
          ruleStatus: null,
          ruleType: msgAuditType,
          page: 1,
          size: 10,
        },
        options: [
          { key: '全部', val: '' },
          { key: yes, val: true },
          { key: no, val: false },
        ],
        xData: [],
        series: [],
        tabCount: {},
        aiRuleOptions: [
          { key: '全部', val: '' },
          { key: '启用', val: true },
          { key: '停用', val: false },
        ],
      }
    },
    created() {
      // 原页先传原始筛选，再按开始、结束日期查询。两次请求的参数不同。
      this.getList()
      this.getData()
      this.findAiAnalysisMsgAudits()
      this.findIYqueMsgRules()
    },
    methods: {
      /** @param {boolean | ''} value */
      changeWarning(value) {
        this.aiQueryParm.warning = value === '' ? null : value
      },
      /** @param {boolean | ''} value */
      changeRuleStatus(value) {
        this.aiRuleParm.ruleStatus = value === '' ? null : value
      },
      openDialog() {
        this.dialogAiVisible = true
      },
      /** @param {import('./conversationApi').Message[]} rows */
      selectMessages(rows) {
        this.multipleSelection = rows.map(row => row.msgId)
      },
      /** @param {{id: Id}[]} rows */
      selectRules(rows) {
        this.multipleSelection = rows.map(row => row.id)
      },
      beginRequest() {
        this.pending++
        this.$store.loading = true
      },
      endRequest() {
        this.$store.loading = --this.pending > 0
      },
      /** @param {Parameters<ConversationApi['getList']>[0]} [page] */
      async getList(page) {
        const current = ++this.latest.messages
        this.beginRequest()
        try {
          const { data, count } = await api.getList(page ?? this.queryParm)
          if (current !== this.latest.messages) return
          this.list = data
          this.total = count ?? 0
          this.multipleSelection = []
        } catch (error) {
          console.error(error)
        } finally {
          this.endRequest()
        }
      },
      /** @param {Id} id */
      async del(id) {
        try {
          await this.$confirm()
          this.beginRequest()
          try {
            await api.del(id)
            this.msgSuccess('删除成功')
            await this.findIYqueMsgRules()
          } finally {
            this.endRequest()
          }
        } catch (error) {
          console.error(error)
        }
      },
      /** @param {Parameters<ConversationApi['findAiAnalysisMsgAudits']>[0]} [page] */
      async findAiAnalysisMsgAudits(page) {
        const current = ++this.latest.analysis
        this.beginRequest()
        try {
          const { data, count } = await api.findAiAnalysisMsgAudits(page ?? this.aiQueryParm)
          if (current !== this.latest.analysis) return
          this.aiList = data
          this.aiTotal = Number(count ?? 0)
          this.multipleSelection = []
        } catch (error) {
          console.error(error)
        } finally {
          this.endRequest()
        }
      },
      /** @param {import('./conversationApi').RuleQuery} [page] */
      async findIYqueMsgRules(page) {
        const current = ++this.latest.rules
        this.beginRequest()
        try {
          const { data, count } = await api.findIYqueMsgRules(page ?? this.aiRuleParm)
          if (current !== this.latest.rules) return
          this.aiRuleList = data
          this.aiRuleTotal = Number(count ?? 0)
          this.multipleSelection = []
        } catch (error) {
          console.error(error)
        } finally {
          this.endRequest()
        }
      },
      async submit() {
        if (this.savingRule) return
        this.loading = this.savingRule = true
        try {
          const editor = this.$refs.aev
          if (!await submitDialog(editor)) return
          if (this.$refs.aev === editor) this.dialogVisible = false
          await this.findIYqueMsgRules()
        } catch (error) {
          console.error(error)
        } finally {
          this.savingRule = false
          this.loading = this.analyzing
        }
      },
      async submitAiVisible() {
        if (this.analyzing) return
        this.loading = this.analyzing = true
        try {
          const editor = this.$refs.synch
          if (await submitDialog(editor) && editor === this.$refs.synch) this.dialogAiVisible = false
        } catch (error) {
          console.error(error)
        } finally {
          this.analyzing = false
          this.loading = this.savingRule
        }
      },
      synchChatMsg() {
        this.beginRequest()
        return api.synchMsg()
          .then(response => this.msgSuccess(response.msg))
          .catch(e => console.error(e))
          .finally(() => this.endRequest())
      },
      buildAISessionWarning() {
        this.beginRequest()
        return api.buildAISessionWarning()
          .then(response => this.msgSuccess(response.msg))
          .catch(e => console.error(e))
          .finally(() => this.endRequest())
      },
      getData() {
        const query = this.queryParm
        this.getList({
          fromName: query.fromName,
          acceptName: query.acceptName,
          startTime: query.time === null ? null : this.formatDate(query.time?.[0]),
          endTime: query.time === null ? null : this.formatDate(query.time?.[1]),
          acceptType,
          page: query.page,
          size: query.size,
        })
      },
      getAIData() {
        const query = this.aiQueryParm
        this.findAiAnalysisMsgAudits({
          warning: query.warning,
          employeeName: query.employeeName,
          customerName: query.customerName,
          startTime: query.time === null ? null : this.formatDate(query.time?.[0]),
          endTime: query.time === null ? null : this.formatDate(query.time?.[1]),
          msgAuditType,
          page: query.page,
          size: query.size,
        })
      },
      getAIRuleData() {
        const query = this.aiRuleParm
        this.findIYqueMsgRules({
          ruleStatus: query.ruleStatus,
          ruleType: msgAuditType,
          page: query.page,
          size: query.size,
        })
      },
      restting() {
        this.queryParm.fromName = null
        this.queryParm.acceptName = null
        this.queryParm.time = null
        this.getData()
      },
      resttingAi() {
        this.aiQueryParm.warning = null
        this.aiQueryParm.employeeName = null
        this.aiQueryParm.customerName = null
        this.aiQueryParm.time = null
        this.getAIData()
      },
      resttingRuleAi() {
        this.aiRuleParm.ruleStatus = null
        this.getAIRuleData()
      },
      formatDate,
      /** @param {unknown} row @param {unknown} column @param {boolean} cellValue */
      formatWarning(row, column, cellValue) {
        return cellValue ? yes : no
      },
      /** @param {unknown} row @param {unknown} column @param {boolean} cellValue */
      formatStartOrStop(row, column, cellValue) {
        return cellValue ? '启用' : '停用'
      },
      /** @param {unknown} row @param {unknown} column @param {boolean} cellValue */
      formatDefaultRule(row, column, cellValue) {
        return cellValue ? '默认' : '非默认'
      },
      /** @param {string | null} startTime @param {string | null} endTime */
      formatDateTimeRange(startTime, endTime) {
        if (!startTime || !endTime) return '-'
        return `${startTime} 至 ${endTime}`
      },
      handleStatusChange() {
        const ids = this.multipleSelection.join(',')
        if (!ids) return
        this.$confirm('是否需要启用或停用该条规则')
          .then(() => {
            return api.batchStartOrStop(ids).then(() => {
              this.msgSuccess('操作成功')
              this.findIYqueMsgRules()
            })
          })
          .catch(e => console.error(e))
      },
    },
  })
}
