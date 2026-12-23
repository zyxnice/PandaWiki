import { useVersionInfo } from '@/hooks';
import { ConstsLicenseEdition } from '@/request/types';
import React from 'react';

/**
 * Shows children only to the editions in permission (none given: to all).
 * There is no "available in edition X" mark: what this repository does not
 * implement is not shown at all. What it implements itself needs no
 * permission, see IMPLEMENTED_FEATURES in constant/version.ts.
 */
const VersionMask = ({
  permission,
  children,
}: {
  permission?: ConstsLicenseEdition[];
  children?: React.ReactNode;
}) => {
  const versionInfo = useVersionInfo();
  if (permission && !permission.includes(versionInfo.permission)) return null;
  return children;
};

export default VersionMask;
