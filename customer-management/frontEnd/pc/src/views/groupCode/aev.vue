<template>
	<div class="">
		<el-form
			ref="form"
			:rules="rules"
			:model="form"
			label-position="right"
			label-width="100px"
			:scroll-into-view-options="true">
			<el-form-item label="渠道名称" prop="chatCodeName">
				<el-input v-model="form.chatCodeName" maxlength="15" show-word-limit clearable placeholder="请输入"></el-input>
				<!-- <div class="g-tip">活码名称创建完成后不可修改</div> -->
			</el-form-item>
			<el-form-item label="活码客群:" prop="chatIds" :error="groupErrorTip">
				<el-select
					v-model="form.yqueChatList"
					value-key="chatId"
					multiple
					collapse-tags
					collapse-tags-tooltip
					:max-collapse-tags="3"
					placeholder="请选择">
					<el-option v-for="item in userList" :key="item.chatId" :label="item.chatName" :value="item" />
				</el-select>
			</el-form-item>

			<el-form-item label="自动备注">
				<el-input v-model="form.remark" maxlength="30" show-word-limit clearable placeholder="请输入"></el-input>
			</el-form-item>


			<el-form-item label="群满是否自动建群:">
				<el-switch v-model="form.autoCreateRoom" :active-value="1" :inactive-value="0"></el-switch>
				<!-- <div class="sub-des">默认以第一个群的群主作为新建群的群主</div> -->
			</el-form-item>
			<template v-if="form.autoCreateRoom" label="">
				<el-form-item label="群名前缀:" prop="roomBaseName">
					<el-input show-word-limit maxlength="20" v-model="form.roomBaseName" placeholder="请输入群名前缀"></el-input>
				</el-form-item>
				<el-form-item label="群起始序号:" prop="roomBaseId">
					<el-input-number v-model="form.roomBaseId" controls-position="right" :min="1"></el-input-number>
				</el-form-item>
			</template>



		</el-form>
	</div>
</template>

<script lang="ts">
import { getGroupList, add, update } from './api'
import { defineComponent, useTemplateRef, type PropType } from 'vue'
import type { FormInstance } from 'element-plus'
import { dictMsgType } from '@/utils/index'
import { authorizationTip, codeForm, type CodeForm, type CodeRow } from '../liveCode/models'
import type { ChatCode } from './models'

export default defineComponent({
	props: { data: { type: Object as PropType<Partial<ChatCode & CodeRow>>, default: () => ({}) } },
	setup() {
		return {
			formRef: useTemplateRef<FormInstance>('form'),
		}
	},
	data() {
		const isLink = location.href.includes('customerLink')
		const form: Partial<ChatCode> & CodeForm = { chatCodeName: '', chatIds: '', users: [], tags: [] }
		const userList: Awaited<ReturnType<typeof getGroupList>>['data'] = []
		return {
			rules: {
				chatCodeName: [{ required: true, message: '请输入活码名称', trigger: 'blur' }],
				users: [
					{
						required: true,
						message: '请选择',
						trigger: 'change',
						validator: (_rule: unknown, value: unknown[], callback: (error?: Error) => void) => {
							if (value.length == 0) {
								callback(new Error('请选择'))
							} else {
								callback()
							}
						},
					},
				],
				weclomeMsg: [{ required: false, message: '必填项', trigger: 'blur' }],
			},
			originForm: {
				beginTime: '',
				endTime: '',
				workCycle: [],
				weclomeMsg: '您好，很高兴为您服务，请问有什么可以帮您？',
			},
			form,
			selectedUserList: [],
			selectedTagList: [],

			userList,
			groupErrorTip: '',
			tagList: [],
			tagErrorTip: '',
			remarkList: [],
			annexLists: [],
			max: 9,
			active: 0,
			dictMsgType,

			isLink,
		}
	},
	computed: {
		j() {
			let { startPeriodAnnex, weclomeMsg, annexLists, periodAnnexLists } = this.form
			return { startPeriodAnnex, weclomeMsg, annexLists, periodAnnexLists }
		},
	},
	watch: {
		data: {
			deep: true,
			immediate: true,
			handler(val: Partial<ChatCode & CodeRow>) {
				const row: Partial<ChatCode & CodeRow> = JSON.parse(JSON.stringify(val || {}))
				this.form = { ...row, ...codeForm(row) }
				this.$nextTick(() => this.formRef?.clearValidate())
			},
		},
	},
	created() {
		this.getGroupList()
	},
	methods: {
		async getGroupList() {
			try {
				const res = await getGroupList()
				this.userList = res.data || []
			} catch (error) {
				this.groupErrorTip = authorizationTip(error)
			}
		},

		async submit() {
			if (!await this.formRef?.validate()) throw new Error('请完善活码信息')
			const form: typeof this.form = JSON.parse(JSON.stringify(this.form))
			return (form.id ? update : add)(form)
				.then(() => {
					this.msgSuccess('操作成功')
				})
				.finally(() => {
					this.$store.loading = false
				})
		},
	},
})
</script>

<style lang="scss" scoped></style>
