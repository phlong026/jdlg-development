<script lang="ts">
import * as api from './api'
import aev from './aev.vue'
import synch from './synch.vue'

import { defineComponent, useTemplateRef } from 'vue'
import type { Id } from '@/utils/http'
import type { Rule } from '../conversationApi'
import { formatDate, type Filters, type ReportRow, type Option, type ReportApi } from '../fileSecurity/report'

const services: ReportApi = api

export default defineComponent({
	setup() {
		return {
			aevRef: useTemplateRef<InstanceType<typeof aev>>('aev'),
			synchRef: useTemplateRef<InstanceType<typeof synch>>('synch'),
		}
	},
	data() {
		const list: ReportRow[] = []
		const aiRuleList: Rule[] = []
		const multipleSelection: Id[] = []
		const queryParmTime: [Date, Date] | null = null
		const options: Option[] = []
		const sourceOptions: Option[] = []
		const queryParm: Filters = {
			userType: null,
			operateType: null,
			opreateSource: null,
			time: null,
			page: 1,
			size: 10,
		}
		return {
			activeName: 'first',
			list,
			aiList: '',
			aiRuleList,
			total: 0,
			multipleSelection, // 多选数据
			loading: false,
			dialogVisible: false, // 弹窗显示控制
			dialogAiVisible: false,
			form: {},
			queryParmTime,
			queryParm,
			options,
			sourceOptions,
			userTypeptions: [
                { key: '微信用户', val: 1 },
                { key: '企微用户', val: 2 },
                { key: '企业员工', val: 3 },
            ]

		}
	},
	components: { aev, synch },
	created() {
		this.getOperations()
		this.getList()
	},
	methods: {
		openDialog() {
			this.dialogAiVisible = true
		},
		getOperations() {
			api.getFileSecurityOperations().then(response => { this.options = response.data })
			api.getFileSecuritySources().then(response => { this.sourceOptions = response.data })
		},
		getList() {
			this.$store.loading = true
			const start = this.queryParmTime?.[0]
			const end = this.queryParmTime?.[1]
			const dates = start && end
				? { startTime: this.formatDate(start), endTime: this.formatDate(end) }
				: {}
			return api.getList({ ...this.queryParm, ...dates })
				.then(response => {
					this.list = response.data
					this.total = Number(response.count ?? 0)
					this.multipleSelection = []
				})
				.catch((e) => console.error(e))
				.finally(() => (this.$store.loading = false))
		},

		async findIYqueMsgRules() {
			if (!services.findIYqueMsgRules) return this.msgError('当前模块未提供消息规则查询接口')
			const response = await services.findIYqueMsgRules({ ruleType: 2, ruleStatus: null, page: 1, size: 10 })
			this.aiRuleList = response.data
		},

		submit() {
			if (!this.aevRef) return
			this.loading = true
			return this.aevRef
				.submit()
				.then(() => {
					this.dialogVisible = false
					return this.findIYqueMsgRules()
				})
				.catch((e) => console.error(e))
				.finally(() => (this.loading = false))
		},

		async synchChatMsg() {
			if (!services.synchMsg) return this.msgError('当前模块未提供消息同步接口')
			try {
				const response = await services.synchMsg()
				this.msgSuccess(response.msg)
			} finally {
				this.$store.loading = false
			}
		},

		restting() {
			this.queryParm.userType = null
			this.queryParm.operateType = null
			this.queryParm.opreateSource = null
			this.queryParmTime = null

			this.getList()
		},

		formatDate,

		submitAiVisible() {
			if (!this.synchRef) return
			this.loading = true
			return this.synchRef
				.submit()
				.then(() => {
					this.dialogAiVisible = false
				})
				.catch((e) => console.error(e))
				.finally(() => (this.loading = false))
		},

	},
})
</script>
<template>
	<div>
		<div class="warning">
			<a href="https://www.iyque.cn?utm_source=iyquecode" target="_blank">
				<strong>
					源雀Scrm-是基于Java源码交付的企微SCRM,帮助企业构建高度自由安全的私域平台。:https://www.iyque.cn/
				</strong>
			</a>
		</div>

		<el-tabs v-model="activeName">

			<div class="g-card">
					<el-form class="searchForm" ref="searchForm" :model="queryParm" label-width="" inline>

						<el-form-item label="时间:">
						<el-date-picker
							v-model="queryParmTime"
							type="daterange"
							range-separator="至"
							start-placeholder="开始日期"
							end-placeholder="结束日期"></el-date-picker>
					    </el-form-item>


						<el-form-item label="操作类型:" prop="operateType">
							<el-select
								v-model="queryParm.operateType"
								collapse-tags
								collapse-tags-tooltip
								:max-collapse-tags="2"
								placeholder="全部"
								style="width: 260px">
								<el-option
									v-for="item in options"
									:key="item.value"
									:label="item.value"
									:value="item.subCode" />
							</el-select>
						</el-form-item>

						<el-form-item label="操作来源:" prop="opreateSource">
							<el-select
								v-model="queryParm.opreateSource"
								collapse-tags
								collapse-tags-tooltip
								:max-collapse-tags="2"
								placeholder="全部"
								style="width: 260px">
								<el-option
									v-for="item in sourceOptions"
									:key="item.value"
									:label="item.value"
									:value="item.subCode" />
							</el-select>
						</el-form-item>

						<el-form-item label="用户类型:" prop="userType">
							<el-select
								v-model="queryParm.userType"
								collapse-tags
								collapse-tags-tooltip
								:max-collapse-tags="2"
								placeholder="全部"
								style="width: 260px">
								<el-option
									v-for="item in userTypeptions"
									:key="item.val"
									:label="item.key"
									:value="item.val" />
							</el-select>
						</el-form-item>


					<el-form-item>
						<el-button type="primary" @click="getList">查询</el-button>
						<el-button @click="restting">重置</el-button>
					</el-form-item>
				</el-form>

					<div class="fxbw">
						<el-button type="primary" @click=";(form = {}), (dialogAiVisible = true)">同步</el-button>
					</div>



					<el-table
						:data="list"
						tooltip-effect="dark"
						highlight-current-row
						@selection-change="(selection: ReportRow[]) => (multipleSelection = selection.map((item) => item.id))">
						<!-- <el-table-column type="selection" width="50" align="center"></el-table-column> -->
						 <el-table-column label="文件操作时间" prop="operateTime" />
						<el-table-column label="文件操作人" prop="userName"/>
						<el-table-column label="用户类型" prop="userType">
							<template #default="{ row }">
							{{ userTypeptions?.find((e) => e.val == row.userType)?.key }}
							</template>
						</el-table-column>

						<el-table-column label="文件操作类型" prop="operateType">
							<template #default="{ row }">
							{{ options?.find((e) => e.subCode == row.operateType)?.value }}
							</template>
						</el-table-column>


						<el-table-column label="文件操作类型" prop="opreateSource">
							<template #default="{ row }">
							{{ sourceOptions?.find((e) => e.subCode == row.opreateSource)?.value }}
							</template>
						</el-table-column>
						<el-table-column label="文件操作说明" prop="operateFileInfo"/>

					</el-table>
					<pagination
						v-show="total > 0"
						:total="total"
						v-model:page="queryParm.page"
						v-model:limit="queryParm.size"
						@pagination="getList()" />

						<el-dialog title="同步" v-model="dialogAiVisible" width="80%" :close-on-click-modal="false">
							<synch v-if="dialogAiVisible" :data="form" ref="synch"></synch>
							<template #footer>
								<el-button @click="dialogAiVisible = false">取消</el-button>
								<el-button type="primary" @click="submitAiVisible" v-loading="loading">确定</el-button>
							</template>
						</el-dialog>
				</div>

		</el-tabs>


	</div>
</template>

<style scoped lang="scss">
.warning {
	padding: 8px 16px;
	background-color: #fff6f7;
	border-radius: 4px;
	border-left: 5px solid #fe6c6f;
	margin: 20px 0;
	line-height: 40px;
}

.like {
	cursor: pointer;
	font-size: 25px;
	display: inline-block;
}
</style>
