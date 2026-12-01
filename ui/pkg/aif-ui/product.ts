import type { IPlugin } from '@shell/core/types';
import suseaiStore from './store/suseai-common';
import {
  PRODUCT,
  MANAGEMENT_CLUSTER,
  SUSEAI_PRODUCT,
  VIRTUAL_TYPES,
  BASIC_TYPES,
  NAV_WEIGHTS,
  PAGE_TYPES
} from './config/suseai';
import type { RancherStore } from './types/rancher-types';
import { checkOperatorConnection, setOperatorStore } from './utils/operator-config';
import { invalidateAccessCache, CRTB_TYPE } from './utils/access';
import { createAccessNavGuard } from './utils/nav-guard';

export { PRODUCT } from './config/suseai';

const AIFACTORY_API_GROUP = 'ai-factory.suse.com';

let removeNavGuard:   (() => void) | null = null;
let removeCrtbWatch:  (() => void) | null = null;

export function init($plugin: IPlugin, store: RancherStore) {
  store.registerModule?.(PRODUCT, suseaiStore);
  setOperatorStore(store);

  const { product, virtualType, basicType, weightType } = $plugin.DSL(store, PRODUCT);

  product({
    icon:              'suseai',
    iconHeader:        require('./assets/SUSE-AI-Factory-Logo_pos-green-horizontal.svg'),
    inStore:           SUSEAI_PRODUCT.inStore,
    isMultiClusterApp: true,
    showClusterSwitcher: false,
    weight:            SUSEAI_PRODUCT.weight,
    // ifHaveGroup: schema-existence check against the ai-factory.suse.com
    // CRD group — the same idiom every first-party Rancher product uses
    // (Apps, Fleet, Explorer), automatically correct for inherited custom
    // roles and group principals. No longer paired with ifHaveType: CRTB_TYPE
    // (an unrelated management-plane capability that would have kept
    // excluding the new aif-viewer/editor/admin tiers from ever seeing the
    // icon, since they have no reason to hold CRTB-create rights).
    // Navigation is further restricted by the nav guard below.
    ifHaveGroup: AIFACTORY_API_GROUP,
    to: {
      name: `c-cluster-${PRODUCT}-${PAGE_TYPES.OVERVIEW}`,
      // `product` is a literal path segment, not a route param; passing it here
      // only earns a "Discarded invalid param(s)" warning from vue-router.
      params: { cluster: MANAGEMENT_CLUSTER },
      meta: { product: PRODUCT, cluster: MANAGEMENT_CLUSTER }
    }
    // ifHaveType and ifHaveGroup are valid at runtime but absent from the
    // published @rancher/shell DSL TypeScript types.
  } as Record<string, unknown>);

  const router = store.state.$router;

  if (router && typeof router.beforeEach === 'function') {
    removeNavGuard?.();
    removeNavGuard = router.beforeEach(createAccessNavGuard(store, PRODUCT));

    // Invalidate the cached access decision when CRTBs change so a mid-session
    // role revocation is caught on the next navigation into the extension.
    removeCrtbWatch?.();
    removeCrtbWatch = store.watch(
      (_, getters) => getters['management/all'](CRTB_TYPE),
      () => invalidateAccessCache()
    );
  }

  VIRTUAL_TYPES.forEach(vType => {
    virtualType({ name: vType.name, label: vType.label, route: vType.route });
  });

  Object.entries(NAV_WEIGHTS).forEach(([type, weight]) => {
    weightType(type, weight, true);
  });

  basicType(BASIC_TYPES);

  void checkOperatorConnection();
}
