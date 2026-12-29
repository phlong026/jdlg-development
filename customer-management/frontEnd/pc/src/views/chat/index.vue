<script>
import * as api from './api'
import aev from './aev.vue'
import synch from './synch.vue'
import { createConversationPage } from '../conversationPage'

export default createConversationPage('customer', api, { aev, synch })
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

				<div class="warning">
					<strong>
						获取员工与客户的聊天内容(目前:仅支持文字内容)
					</strong>
		        </div>
					<el-form class="searchForm" ref="searchForm" :model="queryParm" label-width="" inline>
					<el-form-item label="发送人:" prop="value3">
						<el-input v-model="queryParm.fromName" placeholder=""></el-input>
					</el-form-item>


					<el-form-item label="接收人:" prop="value3">
						<el-input v-model="queryParm.acceptName" placeholder=""></el-input>
					</el-form-item>

					<el-form-item label="时间:">
						<el-date-picker
							v-model="queryParm.time"
							type="daterange"
							range-separator="至"
							start-placeholder="开始日期"
							end-placeholder="结束日期"></el-date-picker>
					</el-form-item>

					<el-form-item>
						<el-button type="primary" @click="getData">查询</el-button>
						<el-button @click="restting">重置</el-button>
					</el-form-item>
				</el-form>



					<div class="fxbw">
						<el-button type="primary" @click="synchChatMsg()">同步会话</el-button>
					</div>
					<el-table
						:data="list"
						tooltip-effect="dark"
						highlight-current-row
						@selection-change="selectMessages">
						<el-table-column label="发送人" prop="fromName" show-overflow-tooltip />
						<el-table-column label="接收人" prop="acceptName"/>
						<el-table-column label="发送内容" prop="content" show-overflow-tooltip />
						<el-table-column label="发送时间" prop="msgTime" />


					</el-table>
					<pagination
						v-show="Number(total) > 0"
						:total="total"
						v-model:page="queryParm.page"
						v-model:limit="queryParm.size"
						@pagination="getList()" />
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
