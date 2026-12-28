<template>
	<div class="">
		<el-form
			ref="form"
			:rules="rules"
			:model="form"
			label-position="right"
			label-width="100px"
			:scroll-into-view-options="true">
			<el-form-item label="渠道名称" prop="codeName">
				<el-input v-model="form.codeName" maxlength="15" show-word-limit clearable placeholder="请输入"></el-input>
				<!-- <div class="g-tip">活码名称创建完成后不可修改</div> -->
			</el-form-item>

			<el-form-item label="活码员工" prop="users" :error="userErrorTip">
				<el-select
					v-model="form.users"
					value-key="id"
					multiple
					collapse-tags
					collapse-tags-tooltip
					:max-collapse-tags="3"
					placeholder="请选择">
					<el-option v-for="item in userList" :key="item.id" :label="item.name" :value="item" />
				</el-select>
			</el-form-item>

			<el-form-item label="免验证">
				<el-switch v-model="form.skipVerify"></el-switch>
				<div class="g-tip">（注:勾选后,客户添加员工好友无需员工确认）</div>
			</el-form-item>

			<template v-if="!isLink">
				<el-form-item label="重复添加">
					<el-switch v-model="form.isExclusive"></el-switch>
					<div class="g-tip">（注:开启后，同一个企业的客户会优先添加到同一个跟进人）</div>
				</el-form-item>

				<el-form-item label="二维码logo" prop="logoUrl">
					<Upload v-model:fileUrl="form.logoUrl" :on-remove="handleRemove">
						<template #tip><div>图片大小不超过2M</div></template>
					</Upload>
				</el-form-item>
			</template>

			<el-form-item label="新客标签" :error="tagErrorTip">
				<el-select
					v-model="form.tags"
					value-key="id"
					multiple
					collapse-tags
					collapse-tags-tooltip
					:max-collapse-tags="3"
					placeholder="请选择">
					<el-option v-for="item in tagList" :key="item.id" :label="item.name" :value="item" />
				</el-select>
			</el-form-item>
			<el-form-item label="自动备注">
				<el-select v-model="form.remarkType" value-key="id" placeholder="请选择">
					<el-option v-for="item in remarkList" :key="item.key" :label="item.val" :value="item.key"></el-option>
				</el-select>
				<div class="g-tip">
					（注:选择后，添加的客户会根据所选自动备注如：【客户名-渠道名】,如果选择为标签类型,则新客标签需要存在）
				</div>
			</el-form-item>

			<WelcomeForm :data="j" ref="WelcomeForm"></WelcomeForm>
		</el-form>
	</div>
	<!-- <CommonTopRight>
      <el-button type="primary" size="default" @click="submit()">确定</el-button>
    </CommonTopRight> -->
</template>

<script lang="ts">
import * as api from './api'
import * as apiLink from './apiLink'
import { getUserList, getTagList, getRemarkList } from '@/api/common'
import { defineComponent, useTemplateRef, type PropType } from 'vue'
import type { FormInstance } from 'element-plus'
import { dictMsgType } from '@/utils/index'
import { authorizationTip, codeForm, type CodeForm, type CodeRow } from '../liveCode/models'
import type { Id } from '@/utils/http'
import type WelcomeForm from '@/components/WelcomeForm.vue'

export default defineComponent({
	props: { data: { type: Object as PropType<Partial<CodeRow>>, default: () => ({}) } },
	setup() {
		return {
			formRef: useTemplateRef<FormInstance>('form'),
			welcomeRef: useTemplateRef<InstanceType<typeof WelcomeForm>>('WelcomeForm'),
		}
	},
	data() {
		const isLink = location.href.includes('customerLink')
		const form: CodeForm = {
			codeName: '', skipVerify: 1, tags: [], users: [],
			remarkType: null, logoUrl: null, startPeriodAnnex: true,
		}
		const userList: Awaited<ReturnType<typeof getUserList>>['data'] = []
		const tagList: Awaited<ReturnType<typeof getTagList>>['data'] = []
		const remarkList: Awaited<ReturnType<typeof getRemarkList>>['data'] = []
		return {
			rules: {
				codeName: [{ required: true, message: '请输入活码名称', trigger: 'blur' }],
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
			userErrorTip: '',
			tagList,
			tagErrorTip: '',
			remarkList,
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
			handler(val: Partial<CodeRow>) {
				const row: Partial<CodeRow> = JSON.parse(JSON.stringify(val || {}))
				this.form = codeForm(row)
				this.$nextTick(() => this.formRef?.clearValidate())
			},
		},
	},
	created() {
		this.getUserList()
		this.getTagList()
		this.getRemarkList()
		// let id = this.$route.query.id
		// if (id) {
		//   this.getDetail(id)
		// }
		let id = this.form.id
		if (id) {
			this.getDetail(id)
		}
	},
	methods: {
		async getUserList() {
			try {
				const res = await getUserList()
				this.userList = res.data || []
			} catch (error) {
				this.userErrorTip = authorizationTip(error)
			}
		},
		async getTagList() {
			try {
				const res = await getTagList()
				this.tagList = res.data || []
			} catch (error) {
				this.tagErrorTip = authorizationTip(error)
			}
		},

		getRemarkList() {
			getRemarkList().then((res) => {
				this.remarkList = res.data || []
			})
		},

		/** 获取详情 */
		handleRemove() {
			this.form.logoUrl = null
		},
		getDetail(id: Id) {
			const { findIYqueMsgAnnexByMsgId, findIYqueMsgPeriodAnnexByMsgId } = this.isLink ? apiLink : api
			findIYqueMsgAnnexByMsgId(id).then((res) => {
				this.form.annexLists = res.data
			})
			this.form.startPeriodAnnex &&
				findIYqueMsgPeriodAnnexByMsgId(id).then((res) => {
						this.form.periodAnnexLists = res.data
				})
		},

		async submit() {
			if (!await this.formRef?.validate()) throw new Error('请完善活码信息')
			const form: typeof this.form = JSON.parse(JSON.stringify(this.form))
			form.tagId = form.tags.map(e => e.id).join(',')
			form.tagName = form.tags.map(e => e.name).join(',')
			form.userId = form.users.map(e => e.id).join(',')
			form.userName = form.users.map(e => e.name).join(',')

			if (!this.welcomeRef) throw new Error('请填写欢迎语')
			Object.assign(form, await this.welcomeRef.submit())
			const { add, update } = this.isLink ? apiLink : api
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
