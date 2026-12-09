// SPDX-License-Identifier: Apache-2.0

import { useTenantRole } from '../auth/session';
import { Badge, PageHeader } from '../components/ui';
import { Routes, Route } from 'react-router-dom';
import { useV1Path } from '../layout/Scope';
import { ImageCatalog, ImageListActions, ImageListTab, MImageList, useImageCount } from './ImageList';
import { usePhone } from '../lib/viewport';
import { useReadOnlyTop } from '../mobile/ReadOnly';
import { Tabs } from '../components/Tabs';
import { NoTenant } from './Deploy';
import { RegistryTab } from './Registry';
import { TrustTab } from './ImageTrust';
import { ExternalRegisterButton, ExternalTab } from './ExternalRegistries';
import { BuildNewMenu, BuildsTab } from './ImageBuilds';
import { ImageUploadPage } from './ImageTools';
import { MBuildsTab, MExternalTab, MRegistryTab, MTrustTab } from './MImageTabs';
import { tr } from '../i18n';

/** 휴대폰 이미지 목록 머리 (UI-M11 ③) */
function MImagesTop({ tenant }: { tenant?: string }) {
  useReadOnlyTop(tr('이미지'), tenant ? tr('테넌트 {tenant} 전용', { tenant: tenant }) : undefined, tr('올리기·태그·지우기·빌드는 넓은 화면에서'), [tenant]);
  return null;
}

export function ImagesPage() {
  const { tenant } = useTenantRole();
  const phone = usePhone();
  const path = useV1Path().replace(/\/$/, '');
  const list = path === '/images';
  const upload = path === '/images/upload';
  const external = path === '/images/external';
  const builds = path.startsWith('/images/builds');
  const buildIds = path === '/images/builds/cache' ? 'UI-87' : path === '/images/builds' ? 'UI-85' : 'UI-86';
  return (
    <ImageCatalog>
      <PageHeader
        title={tr('이미지')}
        ids={list ? 'UI-84 · UI-8A' : upload ? 'UI-88' : external ? 'UI-83' : builds ? buildIds : 'UI-60 · UI-80 · UI-82'}
        actions={
          tenant && !phone ? (
            <>
              <Badge tone="un">{tr('테넌트 {tenant} 전용', { tenant })}</Badge>
              {list && <ImageListActions />}
              {external && <ExternalRegisterButton />}
              {path === '/images/builds' && <BuildNewMenu />}
            </>
          ) : undefined
        }
      />
      {!tenant ? (
        <NoTenant />
      ) : (
        <>
          <ImageTabs />
          {(external || path === '/images/registry') && <StoreTabs />}
          <Routes>
            <Route index element={phone ? <><MImagesTop tenant={tenant} /><MImageList /></> : <ImageListTab />} />
            <Route path="upload" element={<ImageUploadPage />} />
            <Route path="registry" element={phone ? <MRegistryTab /> : <RegistryTab />} />
            <Route path="trust" element={phone ? <MTrustTab /> : <TrustTab />} />
            <Route path="external" element={phone ? <MExternalTab /> : <ExternalTab />} />
            {phone && <Route path="builds" element={<MBuildsTab />} />}
            {phone && <Route path="builds/cache" element={<MBuildsTab />} />}
            <Route path="builds/*" element={<BuildsTab />} />
          </Routes>
        </>
      )}
    </ImageCatalog>
  );
}

function ImageTabs() {
  const path = useV1Path().replace(/\/$/, '');
  const n = useImageCount();
  const store = /^\/images\/(registry|external)/.test(path);
  return (
    <Tabs
      label={tr('이미지 관리 탭')}
      items={[
        { to: '/images', active: path === '/images/upload', label: n === undefined ? tr('이미지') : tr('이미지 ({n})', { n: n }) },
        { to: '/images/registry', label: tr('저장소'), active: store },
        { to: '/images/builds', label: tr('빌드'), end: false },
        { to: '/images/trust', label: tr('신뢰 출처') },
      ]}
    />
  );
}

/** 저장소 탭 안의 내장 · 외부 (캔버스 TenantImages: 저장소는 내장과 외부를 한 탭에) */
function StoreTabs() {
  return (
    <Tabs
      sub
      label={tr('저장소 종류')}
      items={[
        { to: '/images/registry', label: tr('내장 저장소') },
        { to: '/images/external', label: tr('외부 저장소') },
      ]}
    />
  );
}
