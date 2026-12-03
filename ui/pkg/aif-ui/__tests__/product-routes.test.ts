import { describe, expect, it } from 'vitest';
import { BLANK_CLUSTER, PRODUCT_HOME_ROUTE, VIRTUAL_TYPES } from '../config/suseai';

// The product lives on Rancher's global route (cluster "_"), like Fleet, so the
// shell doesn't load the local cluster and users need no permission on it.
describe('product routes', () => {
  it('every page route uses the global cluster', () => {
    for (const vt of VIRTUAL_TYPES) {
      expect(vt.route.params.cluster, vt.name).toBe(BLANK_CLUSTER);
    }
  });

  it('the product home route uses the global cluster', () => {
    expect(PRODUCT_HOME_ROUTE.params.cluster).toBe(BLANK_CLUSTER);
    expect(PRODUCT_HOME_ROUTE.meta.cluster).toBe(BLANK_CLUSTER);
  });
});
