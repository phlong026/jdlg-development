import { defineComponent, useTemplateRef, type PropType } from 'vue'
import type { FormInstance } from 'element-plus'
import type { ApiResponse, Id } from '@/utils/http'
import type { RuleDraft } from '../conversationApi'

export type ReportRow = { id: Id; operateTime: string; userName: string }
export type Option = { value: string; subCode: Id }
export type Period = { startTime: string; endTime: string }
export type RangeForm = { time: [Date, Date] | null }
export type Filters = {
	userType: number | null
	operateType?: Id | null
	opreateSource?: Id | null
	shotType?: Id | null
	page: number
	size: number
} & RangeForm

export function formatDate(date: Date) {
	const month = String(date.getMonth() + 1).padStart(2, '0')
	const day = String(date.getDate()).padStart(2, '0')
	return [date.getFullYear(), month, day].join('-')
}

export function timeForm(action: (period: Period) => Promise<ApiResponse>, message: string, success?: string) {
	return defineComponent({
		props: { data: Object },
		setup() {
			return { formRef: useTemplateRef<FormInstance>('form') }
		},
		data() {
			const form: RangeForm = { time: null }
			return { form, rules: { time: [{ required: true, message, trigger: 'blur' }] } }
		},
		methods: {
			formatDate,
			async submit() {
				if (!await this.formRef?.validate()) throw new Error(message)
				const [start, end] = this.form.time || []
				if (!start || !end) throw new Error(message)
				try {
					const response = await action({ startTime: formatDate(start), endTime: formatDate(end) })
					this.msgSuccess(success ?? response.msg)
				} finally {
					this.$store.loading = false
				}
			},
		},
	})
}

// 文件和截屏报表接口只提供同步。保留旧页面的可选规则操作，不转发到会话分析接口。
export type ReportApi = {
	synchInfo: (period: Period) => Promise<ApiResponse>
} & Partial<Pick<typeof import('../conversationApi'), 'saveOrUpdateMsgRule' | 'findIYqueMsgRules' | 'synchMsg'>>

export function ruleForm(api: ReportApi) {
	return defineComponent({
		props: { data: Object as PropType<RuleDraft> },
		setup() {
			return { formRef: useTemplateRef<FormInstance>('form') }
		},
		data() {
			const form: RuleDraft & { ruleType: 2 } = {
				ruleType: 2, id: this.data?.id ?? null, ruleContent: this.data?.ruleContent ?? '',
			}
			return {
				form,
				rules: { ruleContent: [{ required: true, message: '请输入规则内容', trigger: 'blur' }] },
			}
		},
		methods: {
			async submit() {
				if (!await this.formRef?.validate()) throw new Error('请输入规则内容')
				try {
					if (!api.saveOrUpdateMsgRule) throw new Error('当前模块未提供消息规则保存接口')
					await api.saveOrUpdateMsgRule({ ...this.form })
					this.msgSuccess('操作成功')
				} finally {
					this.$store.loading = false
				}
			},
		},
	})
}
