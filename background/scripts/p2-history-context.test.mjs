import assert from 'node:assert/strict';
import test from 'node:test';
import { environment } from './helpers/crm-harness.mjs';

// The former embedded lead editor was replaced by a role-specific redirect.
// A failed CRM context must neither expose an editor nor grant this redirect.
test('P2 history legacy leads route keeps CRM context failures read-only for both account scopes', async () => {
  for (const scope of ['platform_admin', 'crm_only']) {
    const env = environment();
    env.params = new URLSearchParams('tab=leads&customer=42');
    env.session.user = { ...env.session.user, scope, crmEnabled: true };
    env.session.crmError = '客户上下文暂不可用';
    let refreshes = 0;
    env.session.refresh = () => { refreshes++; };
    const route = await env.mount('customerManagement.tsx');
    assert.equal(route.all(node => node.props.role === 'dialog' || node.type === 'button').length, 0);
    if (scope === 'crm_only') {
      assert.equal(route.all(node => node.type === 'Navigate').length, 0);
      const feedback = route.find(node => node.props.error === env.session.crmError);
      feedback.props.retry();
      assert.equal(refreshes, 1);
    } else {
      const redirect = route.find(node => node.type === 'Navigate');
      assert.equal(redirect.props.to, '/customer-leads');
      assert.equal(redirect.props.replace, true);
      const leads = await env.mount('customerLeads.tsx');
      const follow = leads.button('跟进');
      assert.equal(follow.props.disabled, true);
      follow.props.onClick();
      await leads.flush();
      assert.equal(leads.all(node => node.type === 'textarea').length, 0);
    }
    assert.deepEqual(env.leadWrites, []);
    assert.deepEqual(env.accessWrites, []);
  }
});
