<script lang="ts">
import { defineComponent, type PropType } from 'vue'
import type { FormInstance } from 'element-plus'
import { dictMsgType } from '@/utils/index'
import {
	registerEditor, scrollToAttachment, validateAttachments,
	type Attachment, type Editors, type MessageType,
} from './attachments'

type Period = {
	beginTime: string
	endTime: string
	weclomeMsg: string
	workCycle: string[] | string
	active?: number
	periodMsgAnnexList?: Attachment[]
}
type Welcome = {
	startPeriodAnnex?: boolean
	weclomeMsg?: string
	annexLists: Attachment[]
	periodAnnexLists: Period[]
}

export default defineComponent({
	name: '',
	props: {
		data: { type: Object as PropType<Partial<Welcome>>, default: () => ({}) },
	},
	data() {
		return {
			dictMsgType,
			max: 9,
			active: 0,
			form: { annexLists: [], periodAnnexLists: [] } as Welcome,
			editors: new WeakMap<Attachment[], Editors>(),
			originForm: {
				beginTime: '',
				endTime: '',
				workCycle: [],
				weclomeMsg: '欢迎使用源雀scrm👉http://iyque.cn',
			},
			rules: {
				weclomeMsg: [{ required: true, message: '必填项', trigger: 'blur' }],
			},
		}
	},
	watch: {
		data: {
			deep: true,
			immediate: true,
			handler(val: Partial<Welcome>) {
				const element: Welcome = JSON.parse(JSON.stringify(val || {}))
				element.annexLists ??= []
				element.periodAnnexLists ??= [JSON.parse(JSON.stringify(this.originForm))]
				for (const period of element.periodAnnexLists) {
					if (!Array.isArray(period.workCycle)) period.workCycle = period.workCycle?.split(',') || []
					period.active ??= 0
				}
				this.form = element
			},
		},
	},
	methods: {
		// 各时段独立登记，不能依赖 v-for 引用数组的挂载顺序。
		bindEditor(list: Attachment[] | undefined, index: number, editor: unknown) {
			if (!list) return
			const group = this.editors.get(list) ?? []
			registerEditor(group, index, editor)
			this.editors.set(list, group)
		},
		add(msgtype: MessageType, item?: Period, index?: number) {
			if (this.form.startPeriodAnnex) {
				if (!item || index === undefined) return
				item.periodMsgAnnexList ??= []
				item.active = item.periodMsgAnnexList.push({ msgtype, [msgtype]: {} }) - 1
				setTimeout(() => {
					const bottom = this.$refs.bottom as HTMLElement[] | null
					scrollToAttachment(bottom?.[index] ?? null)
				}, 100)
			} else {
				this.active = this.form.annexLists.push({ msgtype, [msgtype]: {} }) - 1
				setTimeout(() => scrollToAttachment(this.$refs.bottom as HTMLElement | null), 100)
			}
		},
		remove(nameIndex: number, item?: Period) {
			this.$confirm().then(() => {
				const list = item ? item.periodMsgAnnexList : this.form.annexLists
				if (!list) return
				list.splice(nameIndex, 1)
				if (item) {
					if (nameIndex <= (item.active ?? 0)) item.active = list.length - 1
				} else if (nameIndex <= this.active) {
					this.active = list.length - 1
				}
				if (!list.length) {
					const form = this.$refs.form as FormInstance
					form.clearValidate('weclomeMsg')
				}
			})
		},
		async submit() {
			const original = this.form
			const form: Welcome = JSON.parse(JSON.stringify(original))
			if (form.startPeriodAnnex) {
				form.annexLists = []
				await Promise.all(form.periodAnnexLists.map(async (period, index) => {
					period.workCycle = String(period.workCycle)
					const list = original.periodAnnexLists[index].periodMsgAnnexList
					if (list && !(await validateAttachments(period.periodMsgAnnexList, this.editors.get(list)))) {
						throw new Error('分时欢迎语附件校验失败')
					}
				}))
			} else {
				form.periodAnnexLists = []
				const formRef = this.$refs.form as FormInstance
				if (form.annexLists.length && !(await formRef.validate())) throw new Error('请填写欢迎语')
				if (!(await validateAttachments(form.annexLists, this.editors.get(original.annexLists)))) {
					throw new Error('欢迎语附件校验失败')
				}
			}
			return form
		},
	},
})
</script>

<template>
	<el-form
		ref="form"
		:model="form"
		label-position="right"
		label-width="100px"
		:rules="rules"
		:scroll-into-view-options="true">
		<el-form-item label="分时段">
			<el-switch v-model="form.startPeriodAnnex"></el-switch>
			<div class="g-tip">开启后，根据添加时间发送当前时段欢迎语</div>
		</el-form-item>

		<template v-if="!form.startPeriodAnnex">
			<el-form-item label="欢迎语" prop="weclomeMsg" :required="form.annexLists?.length > 0">
				<TextareaExtend
					v-model="form.weclomeMsg"
					:toolbar="['emoji', 'insertCustomerNickName']"
					maxlength="200"
					show-word-limit
					placeholder="请输入"
					:autosize="{ minRows: 5, maxRows: 20 }"
					clearable
					:autofocus="false" />
			</el-form-item>
			<el-form-item label="欢迎语附件" prop="">
				<el-popover
					trigger="hover"
					:content="'最多添加' + max + '个'"
					placement="top-start"
					:disabled="form.annexLists?.length < max">
					<template #reference>
						<el-dropdown @command="add" :disabled="form.annexLists?.length >= max">
							<el-button type="primary" class="mb10">添加</el-button>
							<template #dropdown>
								<el-dropdown-menu trigger="click">
									<el-dropdown-item v-for="(item, index) in dictMsgType" :key="index" :command="item.type">
										<el-button text>{{ item.name }}</el-button>
									</el-dropdown-item>
								</el-dropdown-menu>
							</template>
						</el-dropdown>
					</template>
				</el-popover>
				<el-alert
					title="注: 1.图片:10MB,支持JPG,PNG格式; 2.视频:10MB,支持MP4格式; 3.普通文件:20MB"
					type="error"
					:closable="false"></el-alert>
				<br />
				<el-tabs ref="tabs" v-model="active" type="card" class="" closable @tab-remove="remove">
					<el-tab-pane
						v-for="(item, index) in form.annexLists"
						:key="index"
						:label="dictMsgType[item.msgtype].name"
						:name="index">
						<MessageContentForm :type="item.msgtype" :ref="(el: unknown) => bindEditor(form.annexLists, index, el)" :form="item[item.msgtype]" />
					</el-tab-pane>
				</el-tabs>
				<div ref="bottom"></div>
			</el-form-item>
		</template>

		<!-- 时段欢迎语 -->
		<el-form-item required v-if="form.startPeriodAnnex" label="欢迎语">
			<template
				v-for="(item, index) in form.periodAnnexLists"
				:key="index + 'welcom'">
				<el-card class="roster-card">
					<el-button
						class="fr"
						v-if="index !== 0"
						text
						icon="el-icon-delete"
						@click="
							$confirm().then(() => {
								form.periodAnnexLists.splice(index, 1)
							})
						">
						删除
					</el-button>
					<el-form-item label="工作周期">
						<el-checkbox-group v-model="item.workCycle">
							<el-checkbox label="1">周一</el-checkbox>
							<el-checkbox label="2">周二</el-checkbox>
							<el-checkbox label="3">周三</el-checkbox>
							<el-checkbox label="4">周四</el-checkbox>
							<el-checkbox label="5">周五</el-checkbox>
							<el-checkbox label="6">周六</el-checkbox>
							<el-checkbox label="7">周日</el-checkbox>
						</el-checkbox-group>
					</el-form-item>
					<el-form-item label="时间段">
						<el-time-select
							v-model="item.beginTime"
							v-bind="{
								start: '00:00',
								end: '23:59',
								step: '00:30',
							}"
							style="width: 160px"
							:max-time="item.endTime"
							placeholder="选择时间"></el-time-select>
						——
						<el-time-select
							v-bind="{
								start: '00:00',
								end: '23:59',
								step: '00:30',
							}"
							style="width: 160px"
							:min-time="item.beginTime || null"
							v-model="item.endTime"
							placeholder="选择时间"></el-time-select>
					</el-form-item>
					<el-form-item label="欢迎语">
						<TextareaExtend
							v-model="item.weclomeMsg"
							:toolbar="['emoji', 'insertCustomerNickName']"
							maxlength="200"
							show-word-limit
							placeholder="请输入欢迎语"
							:autosize="{ minRows: 5, maxRows: 20 }"
							clearable />
					</el-form-item>
					<el-form-item label="欢迎语附件" prop="" style="margin-bottom: 0">
						<el-popover
							trigger="hover"
							:content="'最多添加' + max + '个'"
							placement="top-start"
							:disabled="(item.periodMsgAnnexList?.length ?? 0) < max">
							<template #reference>
								<el-dropdown
									@command="(msgtype: MessageType) => add(msgtype, item, index)"
									:disabled="(item.periodMsgAnnexList?.length ?? 0) >= max">
									<el-button type="primary" class="mb10">添加</el-button>
									<template #dropdown>
										<el-dropdown-menu trigger="click">
											<el-dropdown-item v-for="(unit, unique) in dictMsgType" :key="unique" :command="unit.type">
												<el-button text>{{ unit.name }}</el-button>
											</el-dropdown-item>
										</el-dropdown-menu>
									</template>
								</el-dropdown>
							</template>
						</el-popover>
						<el-alert
							title="注: 1.图片:10MB,支持JPG,PNG格式; 2.视频:10MB,支持MP4格式; 3.普通文件:20MB"
							type="error"
							:closable="false"></el-alert>
						<br />
						<el-tabs
							ref="tabs"
							v-model="item.active"
							type="card"
							class=""
							closable
							@tab-remove="(name: number) => remove(name, item)">
							<el-tab-pane
								v-for="(unit, unique) in item.periodMsgAnnexList"
								:key="unique"
								:label="dictMsgType[unit.msgtype].name"
								:name="unique">
								<MessageContentForm :type="unit.msgtype" :ref="(el: unknown) => bindEditor(item.periodMsgAnnexList, unique, el)" :form="unit[unit.msgtype]" />
							</el-tab-pane>
						</el-tabs>
						<div ref="bottom"></div>
					</el-form-item>
				</el-card>
			</template>
			<div class="mt20">
				<el-button type="primary" plain @click="form.periodAnnexLists.push({ ...originForm, workCycle: [], active: 0 })">
					+添加工作周期
				</el-button>
			</div>
		</el-form-item>
	</el-form>
</template>

<style lang="scss" scoped>
.roster-card:not(:first-child) {
	margin-top: 20px;
}
</style>
