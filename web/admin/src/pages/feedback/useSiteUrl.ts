import { getApiV1KnowledgeBaseDetail } from '@/request';
import { useEffect, useState } from 'react';

/**
 * Address of the knowledge base's web site, '' while loading or when none is
 * configured. A document is at `${siteUrl}/node/${id}`.
 */
export const useSiteUrl = (kb_id: string) => {
  const [siteUrl, setSiteUrl] = useState('');

  useEffect(() => {
    if (!kb_id) return;
    let current = true;
    getApiV1KnowledgeBaseDetail({ id: kb_id }).then(res => {
      if (!current) return;
      const access = res.access_settings;
      const host = access?.hosts?.[0] || '';
      let url = access?.base_url || '';
      if (!url && host) {
        if (access?.ssl_ports?.length) {
          url = access.ssl_ports.includes(443)
            ? `https://${host}`
            : `https://${host}:${access.ssl_ports[0]}`;
        } else if (access?.ports?.length) {
          url = access.ports.includes(80)
            ? `http://${host}`
            : `http://${host}:${access.ports[0]}`;
        }
      }
      setSiteUrl(url);
    });
    return () => {
      current = false;
    };
  }, [kb_id]);

  return siteUrl;
};
