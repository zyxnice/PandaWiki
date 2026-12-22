// Hand-written wrapper: loads the license at startup.
import { getApiV1License } from './pro/License';
import type { DomainLicenseResp } from './pro/types';

/**
 * Resolves to the license, or null when it could not be loaded. The
 * open-source backend has no license endpoint; that 404 is not shown and the
 * caller keeps the default free edition. Any other failure (5xx, network,
 * 401) is still shown by the request client.
 */
export const fetchLicense = (): Promise<DomainLicenseResp | null> =>
  getApiV1License({ silentRouteNotFound: true }).then(
    res => res ?? null,
    () => null,
  );
