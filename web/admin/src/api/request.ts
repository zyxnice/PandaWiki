import type { AxiosRequestConfig } from 'axios';

import httpRequest from '@/request/httpClient';

/** The calls of src/api in axios' terms, sent by the generated client. */
const request = <T>({
  url = '',
  params,
  data,
  ...options
}: Omit<AxiosRequestConfig, 'responseType'>): Promise<T> =>
  httpRequest<{ data?: T }>({
    ...options,
    path: `/${url.replace(/^\//, '')}`,
    query: params,
    body: data,
  }) as Promise<T>;

export default request;
