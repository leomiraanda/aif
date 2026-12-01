// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import { mount } from '@vue/test-utils';
import type { ComponentCustomProperties } from 'vue';
import SecretRefField from '../SecretRefField.vue';

vi.mock('@shell/components/form/SecretSelector', () => ({
  default: { name: 'SecretSelector', props: ['value'], template: '<div class="secret-selector" />' },
}));

function mountField(schemaFor: (type: string) => unknown, value?: Record<string, any>) {
  const store = {
    getters: {
      currentStore:         () => 'cluster',
      'cluster/schemaFor':  vi.fn(schemaFor),
    },
  };

  return mount(SecretRefField, {
    props:  { value, namespace: 'aif-operator', secretNameLabel: 'Secret', keyNameLabel: 'Key' },
    global: { config: { globalProperties: { $store: store } as unknown as ComponentCustomProperties } },
  });
}

describe('SecretRefField', () => {
  it('renders the Rancher SecretSelector when the user can read Secrets', () => {
    const wrapper = mountField((type) => (type === 'secret' ? { id: 'secret' } : null));

    expect(wrapper.find('.secret-selector').exists()).toBe(true);
  });

  it('renders the reference as read-only text instead of querying Secrets when the user cannot read them', () => {
    const wrapper = mountField(() => null, { valueFrom: { secretKeyRef: { name: 'suse-registry', key: 'token' } } });

    expect(wrapper.find('.secret-selector').exists()).toBe(false);
    expect(wrapper.find('[data-testid="secret-ref-readonly"]').text()).toContain('suse-registry');
    expect(wrapper.find('[data-testid="secret-ref-readonly"]').text()).toContain('token');
  });

  it('shows a placeholder when the reference is empty and Secrets are not readable', () => {
    const wrapper = mountField(() => null, undefined);

    expect(wrapper.find('[data-testid="secret-ref-readonly"]').text()).toContain('—');
  });

  it('treats a throwing schema lookup as "cannot read Secrets"', () => {
    const wrapper = mountField(() => {
      throw new Error("Schemas aren't loaded yet");
    });

    expect(wrapper.find('.secret-selector').exists()).toBe(false);
  });
});
