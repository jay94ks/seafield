// SPDX-License-Identifier: Apache-2.0

/** "정지 순서대로"의 지금 단계: ① 임시 정지 → ② 정지 의결 → ③ 임시 정지 풀기 */
export type StopStage = 'hold' | 'vote' | 'release' | 'done';

/**
 * 서버는 단계를 기억하지 않는다. 자리의 의결 상태와 걸려 있는 자리 전체 임시 정지 수로 정한다.
 * skipped는 창에서 "못 건 노드는 두고 의결로"를 고른 것이며, 건 노드가 없어도 ②로 간다.
 */
export const stopStage = (votedOff: boolean, holds: number, skipped = false): StopStage =>
  votedOff ? (holds ? 'release' : 'done') : holds || skipped ? 'vote' : 'hold';
