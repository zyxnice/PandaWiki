// Hand-written wrapper for document and folder permissions (backend
// handler/v1/node.go) with the fields the generated client (Node.ts,
// NodePermission.ts) does not have: inheritance, "apply to children" and
// confirm_widen. A change that would let more people see, open or ask about
// documents is answered with code 40010 and its impact, without a toast;
// utils/nodeAcl.withWidenConfirm asks and sends it again confirmed.
import httpRequest, { ContentType } from './httpClient';
import type { DomainNodeGroupDetail, DomainNodePermissions } from './types';
import { NODE_ACL_WIDEN_CODE } from '@/utils/nodeAcl';

const silent = { silentErrorCodes: [NODE_ACL_WIDEN_CODE] };

/** GET /api/v1/node/permission with the inheritance fields */
export type NodePermission = {
  id: string;
  permissions?: DomainNodePermissions;
  /** takes its parent folder's permissions (the values above are the result) */
  inherit?: boolean;
  /** the folder they come from; absent: the top level (open) */
  inherit_from?: { id: string; name: string };
  answerable_groups?: DomainNodeGroupDetail[];
  visitable_groups?: DomainNodeGroupDetail[];
  visible_groups?: DomainNodeGroupDetail[];
};

export const getNodePermission = (query: { kb_id: string; id: string }) =>
  httpRequest<NodePermission>({
    path: '/api/v1/node/permission',
    method: 'GET',
    query,
    format: 'json',
  });

export type NodePermissionEdit = {
  kb_id: string;
  ids: string[];
  /** take the parent folder's permissions; the rest is then ignored */
  inherit?: boolean;
  /** each open, partial or closed (required unless inherit) */
  permissions?: DomainNodePermissions;
  /** groups of the partial levels; none = nobody */
  answerable_groups?: number[];
  visitable_groups?: number[];
  visible_groups?: number[];
  /** everything below the given folders takes them too */
  apply_to_children?: boolean;
  confirm_widen?: boolean;
};

export const editNodePermission = (body: NodePermissionEdit) =>
  httpRequest<{ changed: number }>({
    path: '/api/v1/node/permission/edit',
    method: 'PATCH',
    body,
    type: ContentType.Json,
    format: 'json',
    ...silent,
  });

export const moveNode = (body: {
  kb_id: string;
  id: string;
  parent_id?: string;
  prev_id?: string;
  next_id?: string;
  confirm_widen?: boolean;
}) =>
  httpRequest<null>({
    path: '/api/v1/node/move',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
    ...silent,
  });

export const batchMoveNodes = (body: {
  kb_id: string;
  ids: string[];
  parent_id?: string;
  confirm_widen?: boolean;
}) =>
  httpRequest<null>({
    path: '/api/v1/node/batch_move',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
    ...silent,
  });

export const moveNodesToNav = (body: {
  kb_id: string;
  ids: string[];
  nav_id: string;
  confirm_widen?: boolean;
}) =>
  httpRequest<null>({
    path: '/api/v1/node/move/nav',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
    ...silent,
  });
