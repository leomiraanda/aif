// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import type { ComponentCustomProperties } from 'vue';
import Blueprints from '../Blueprints.vue';
import { currentUserId, hasAifVerb } from '../../utils/access';
import type { Blueprint } from '../../types/blueprint-types';

vi.mock('../../utils/access', () => ({ hasAifVerb: vi.fn(), currentUserId: vi.fn().mockResolvedValue('u-me') }));

vi.mock('../../utils/blueprint-api', () => ({
  listBlueprints:            vi.fn().mockResolvedValue({ items: [] }),
  deleteBlueprint:           vi.fn(),
  updateBlueprintDeprecated: vi.fn(),
  groupBlueprintsByFamily:   vi.fn(() => new Map()),
  latestVersion:             vi.fn((versions: Blueprint[]) => versions[0]),
  sourceFor:                 vi.fn(() => 'Custom'),
}));

vi.mock('../../utils/operator-api', () => ({
  listAIWorkloads: vi.fn().mockResolvedValue({ items: [] }),
}));

vi.mock('../../utils/catalog-api', () => ({
  listCatalogs:        vi.fn().mockResolvedValue({ items: [] }),
  catalogDisplayName:  vi.fn((id: string) => id),
  familiesInCatalog:   vi.fn(() => new Set()),
}));

vi.mock('../../utils/operator-config', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../utils/operator-config')>()),
  checkOperatorConnection:   vi.fn().mockResolvedValue(undefined),
  getConnectionError:        vi.fn(),
  isOperatorUnreachable:     vi.fn().mockReturnValue(false),
  recheckOperatorConnection: vi.fn(),
}));

function testBlueprint(createdBy?: string): Blueprint {
  return {
    apiVersion: 'ai-factory.suse.com/v1alpha1',
    kind:       'Blueprint',
    metadata:   {
      name:        'custom-1.0.0',
      annotations: createdBy ? { 'ai-factory.suse.com/created-by': createdBy } : undefined,
    },
    spec: { version: '1.0.0', displayName: 'Custom', components: [] },
  } as unknown as Blueprint;
}

async function mountBlueprints() {
  const store = { getters: { 'i18n/t': (key: string) => key }, dispatch: vi.fn() };
  const wrapper = mount(Blueprints, {
    global: {
      mocks:  { t: (key: string) => key },
      config: {
        globalProperties: {
          $store: store, $router: { push: vi.fn() }, $route: { params: { cluster: 'local' }, query: {} },
        } as unknown as ComponentCustomProperties,
      },
      stubs: {
        Banner: true, Checkbox: true, ActionMenuShell: true, AppModal: true,
        OperatorErrorBanner: true, BlueprintDetailPanel: true, BlueprintSourceBadge: true, BlueprintPartnerLogo: true,
      },
    },
  });

  await flushPromises();

  return wrapper;
}

describe('Blueprints tile actions — permission gating', () => {
  it('shows Edit/Deprecate/Delete for a user with update/delete on blueprints, without Rancher admin', async () => {
    vi.mocked(hasAifVerb).mockReturnValue(true);

    const wrapper = await mountBlueprints();
    const actions = (wrapper.vm as any).tileActions('custom', [testBlueprint()]);

    expect(actions.map((a: any) => a.action)).toEqual(expect.arrayContaining(['edit', 'deprecate', 'delete']));
  });

  it('hides every tile action for a viewer-only user (Copy leads to a create they cannot do)', async () => {
    vi.mocked(hasAifVerb).mockReturnValue(false);

    const wrapper = await mountBlueprints();
    const actions = (wrapper.vm as any).tileActions('custom', [testBlueprint()]);

    expect(actions.map((a: any) => a.action)).toEqual([]);
  });

  it('gates each action on its own verb: Copy needs create, Deprecate needs update, Delete needs delete', async () => {
    // A custom role with create on blueprints only (the aif-editor role).
    vi.mocked(hasAifVerb).mockImplementation((_s, resource, method) => resource === 'blueprints' && method === 'POST');

    const wrapper = await mountBlueprints();
    const actions = (wrapper.vm as any).tileActions('custom', [testBlueprint()]).map((a: any) => a.action);

    expect(actions).toContain('copy');
    expect(actions).not.toContain('deprecate');
    expect(actions).not.toContain('delete');
  });

  // Edit saves a new version of the family. Non-admins may add versions only to
  // families whose every version they created (the operator enforces the same).
  describe('Edit (new version) for a create-only user', () => {
    const createOnly = () => vi.mocked(hasAifVerb).mockImplementation((_s, resource, method) => resource === 'blueprints' && method === 'POST');

    it('is offered when the user created every version of the family', async () => {
      createOnly();
      const wrapper = await mountBlueprints();
      const actions = (wrapper.vm as any).tileActions('custom', [testBlueprint('u-me'), testBlueprint('u-me')]).map((a: any) => a.action);

      expect(actions).toContain('edit');
    });

    it.each([
      ['another user created it', [testBlueprint('u-other')]],
      ['it ships with the product or a catalog (no creator)', [testBlueprint()]],
      ['one version is someone else\'s', [testBlueprint('u-me'), testBlueprint('u-other')]],
    ])('is not offered when %s, while Copy still is', async (_name, versions) => {
      createOnly();
      const wrapper = await mountBlueprints();
      const actions = (wrapper.vm as any).tileActions('custom', versions).map((a: any) => a.action);

      expect(actions).toContain('copy');
      expect(actions).not.toContain('edit');
    });

    it('is not offered when the current user cannot be determined', async () => {
      createOnly();
      vi.mocked(currentUserId).mockResolvedValueOnce(null);
      const wrapper = await mountBlueprints();
      const actions = (wrapper.vm as any).tileActions('custom', [testBlueprint('u-me')]).map((a: any) => a.action);

      expect(actions).not.toContain('edit');
    });

    it('is offered on any family to a user who may update Blueprints', async () => {
      vi.mocked(hasAifVerb).mockReturnValue(true);
      const wrapper = await mountBlueprints();
      const actions = (wrapper.vm as any).tileActions('custom', [testBlueprint()]).map((a: any) => a.action);

      expect(actions).toContain('edit');
    });
  });
});

describe('Blueprints page buttons — permission gating', () => {
  it('disables Create without create on blueprints, and tile Install without create on aiworkloads', async () => {
    vi.mocked(hasAifVerb).mockReturnValue(false);

    const wrapper = await mountBlueprints();

    expect((wrapper.vm as any).canCreateBlueprint).toBe(false);
    expect((wrapper.vm as any).canInstallBlueprint).toBe(false);
    expect(wrapper.find('[data-testid="blueprint-create"]').attributes('disabled')).toBeDefined();
  });

  it('enables them with the matching grants', async () => {
    vi.mocked(hasAifVerb).mockReturnValue(true);

    const wrapper = await mountBlueprints();

    expect((wrapper.vm as any).canCreateBlueprint).toBe(true);
    expect((wrapper.vm as any).canInstallBlueprint).toBe(true);
    expect(wrapper.find('[data-testid="blueprint-create"]').attributes('disabled')).toBeUndefined();
  });
});
