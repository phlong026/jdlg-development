<template>
	<div class="">
				<el-form
					ref="form"
					:rules="rules"
					:model="form"
					label-position="right"
					label-width="100px"
					:scroll-into-view-options="true">
					<el-form-item label="时间:" prop="time" aria-required="true">
						<el-date-picker
							v-model="form.time"
							type="daterange"
							range-separator="至"
							start-placeholder="开始日期"
							end-placeholder="结束日期"></el-date-picker>
							<br/>
							<span style="color: #f00; font-size: 12px;">
                              开始日期与结束日期不可超过14天
                         </span>
					</el-form-item>
		        </el-form>
	</div>
</template>

<script lang="ts">
import { synchInfo } from './api'
import { timeForm } from '../fileSecurity/report'

export default timeForm(synchInfo, '请输入同步的数据日期', '操作成功')
</script>

<style lang="scss" scoped></style>
