<template>
	<div class="">
		<el-form
			ref="form"
			:rules="rules"
			:model="form"
			label-position="right"
			label-width="100px"
			:scroll-into-view-options="true">
			<el-form-item label="规则内容" prop="ruleContent">
				<el-input type="textarea" :rows="4" v-model="form.ruleContent" maxlength="100" show-word-limit clearable placeholder="请输入"></el-input>
				<br/>
							<span style="color: #f00; font-size: 12px;">
                               请清晰填写相关规则
                         </span>
			</el-form-item>
		</el-form>
	</div>
</template>

<script lang="ts">
import { saveOrUpdateMsgRule } from './api'
import { createRuleDialog } from '../conversationDialogs'

export default createRuleDialog(3, saveOrUpdateMsgRule)
</script>

<style lang="scss" scoped></style>
