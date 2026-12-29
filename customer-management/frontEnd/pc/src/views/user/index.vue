<script lang="ts">
import { defineComponent } from 'vue'
import type { Params } from '@/utils/http'
import { getList, synchIyqueUser, type StaffRow } from './api'
import { formatDate } from '../conversationDialogs'

export default defineComponent({
	data() {
		const list: StaffRow[] = []
		const multipleSelection: string[] = []
		const queryParm: { name: string | null; page: number; size: number } = { name: null, page: 1, size: 10 }
		return {
			activeName: 'first',
			list,
			total: 0,
			multipleSelection,
			loading: false,
			dialogVisible: false,
			form: {},
			queryParm,
			options: [],
			xData: [],
			series: [],
			tabCount: {},
		}
	},
	created() {
		this.getList()
	},
	methods: {
		selectUsers(rows: StaffRow[]) {
			this.multipleSelection = rows.map(row => row.userId)
		},
		getList(page?: Params) {
			this.$store.loading = true
			return getList(page ?? this.queryParm)
				.then(response => {
					this.list = response.data
					this.total = Number(response.count ?? 0)
					this.multipleSelection = []
				})
				.catch(e => console.error(e))
				.finally(() => (this.$store.loading = false))
		},
		getData() {
			return this.getList({ ...this.queryParm })
		},
		synchUser() {
			this.$store.loading = true
			return synchIyqueUser()
				.then(response => this.msgSuccess(response.msg))
				.catch(e => console.error(e))
				.finally(() => (this.$store.loading = false))
		},
		restting() {
			this.queryParm.name = null
			this.getData()
		},
		formatStatus(row: StaffRow) {
			const statuses: Record<number, string> = { 1: '已激活', 2: '已禁用', 4: '未激活', 5: '退出企业' }
			return statuses[Number(row.status)] || '未知状态'
		},
		formatDate,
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


		<div class="g-card">
					<el-form class="searchForm" ref="searchForm" :model="queryParm" label-width="" inline>
					<el-form-item label="员工名称:" prop="value3">
						<el-input v-model="queryParm.name" placeholder=""></el-input>
					</el-form-item>


					<el-form-item>
						<el-button type="primary" @click="getData">查询</el-button>
						<el-button @click="restting">重置</el-button>
					</el-form-item>
				</el-form>

					<div class="fxbw">
						<el-button type="primary" @click="synchUser()">同步员工</el-button>
					</div>
					<el-table
						:data="list"
						tooltip-effect="dark"
						highlight-current-row
						@selection-change="selectUsers">
						<el-table-column label="员工名称" prop="name" />
						<el-table-column label="员工状态" prop="status" :formatter="formatStatus"></el-table-column>
						<el-table-column label="职务" prop="position" />

					</el-table>
					<pagination
						v-show="total > 0"
						:total="total"
						v-model:page="queryParm.page"
						v-model:limit="queryParm.size"
						@pagination="getList()" />
				</div>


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
