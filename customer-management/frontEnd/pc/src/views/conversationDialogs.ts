import { defineComponent, type PropType } from 'vue'
import type { AuditType, DateRange, RuleDraft, buildAISessionWarning, saveOrUpdateMsgRule } from './conversationApi'

export function formatDate(date: Date) {
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return [date.getFullYear(), month, day].join('-')
}

async function validate(form: unknown) {
  if (!form || typeof form !== 'object' || !('validate' in form) || typeof form.validate !== 'function') return false
  return (await form.validate()) === true
}

export async function submitDialog(dialog: unknown) {
  if (!dialog || typeof dialog !== 'object' || !('submit' in dialog) || typeof dialog.submit !== 'function') return false
  return (await dialog.submit()) === true
}

export function createRuleDialog(ruleType: AuditType, save: typeof saveOrUpdateMsgRule) {
  return defineComponent({
    props: { data: Object as PropType<Partial<RuleDraft>> },
    data() {
      return {
        rules: { ruleContent: [{ required: true, message: '请输入规则内容', trigger: 'blur' }] },
        form: { ruleType, id: this.data?.id, ruleContent: this.data?.ruleContent ?? '' },
      }
    },
    methods: {
      async submit() {
        if (!await validate(this.$refs.form)) return false
        await save({ ...this.form })
        this.msgSuccess('操作成功')
        return true
      },
    },
  })
}

export function createRangeDialog(msgAuditType: AuditType, analyze: typeof buildAISessionWarning) {
  return defineComponent({
    props: { data: Object },
    data() {
      const form: { time: DateRange | null } = { time: null }
      return {
        rules: { time: [{ required: true, message: '请输入员工与客户的聊天时间段', trigger: 'blur' }] },
        form,
      }
    },
    methods: {
      formatDate,
      async submit() {
        if (!await validate(this.$refs.form)) return false
        const range = this.form.time
        if (!range || range.length !== 2 || !range.every(date => date instanceof Date && Number.isFinite(date.getTime()))) return false
        await analyze({ msgAuditType, startTime: formatDate(range[0]), endTime: formatDate(range[1]) })
        this.msgSuccess('操作成功')
        return true
      },
    },
  })
}
