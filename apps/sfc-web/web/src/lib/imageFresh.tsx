// SPDX-License-Identifier: Apache-2.0

// 태그 이미지의 새 digest · 로컬 사본 표시 (devel/design/image-tags.md 5단계, 웹 응답 필드).
// 값이 없으면 아무것도 그리지 않는다: sfcd가 imageLatest·imageUpdate·imageSource를 채우기 전에는 보이지 않는다.
import type { DImageFreshness } from '../api/dto';
import { Badge, type Tone } from '../components/ui';
import { tr } from '../i18n';

export const shortSha = (d?: string) => (d ? d.replace(/^(?:.*@)?sha256:([0-9a-f]{8})[0-9a-f]*$/, 'sha256:$1…') : '');

export function imageNotes(x: DImageFreshness): { tone: Tone; label: string; title: string }[] {
  const out: { tone: Tone; label: string; title: string }[] = [];
  if (x.imageUpdate)
    out.push({
      tone: 'pr',
      label: tr('새 이미지 있음'),
      title: tr('태그가 다른 이미지({latest})로 옮겨졌습니다. 이 컨테이너는 {digest}로 만들어졌습니다. 같은 app.yaml로 다시 배포하면 이 서비스를 새로 만듭니다.', { latest: shortSha(x.imageLatest) || '—', digest: shortSha(x.imageDigest) || '—' }),
    });
  if (x.imageSource === 'registry-unreachable') out.push({ tone: 'wa', label: tr('로컬 사본'), title: tr('저장소에 닿지 않아 노드에 있던 이미지로 만들었습니다. 태그가 옮겨졌는지 확인하지 못했습니다.') });
  if (x.imageSource === 'registry-missing') out.push({ tone: 'wa', label: tr('로컬 사본'), title: tr('저장소에 이 태그가 없어 노드에 있던 이미지로 만들었습니다.') });
  return out;
}

export function ImageNotes({ x }: { x: DImageFreshness }) {
  const n = imageNotes(x);
  if (!n.length) return null;
  return (
    <>
      {n.map((b) => (
        <span key={b.label} title={b.title}>
          {' '}
          <Badge tone={b.tone}>{b.label}</Badge>
        </span>
      ))}
    </>
  );
}
