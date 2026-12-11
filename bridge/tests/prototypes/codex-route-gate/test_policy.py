
"""Actual test-only coordinator and byte-splice properties; no network."""
from pathlib import Path
import random
import tempfile
import unittest

from policy import ReviewedRoute, Rejected, pinned_body

A='aihub/Astra'
B='shuaiapi/Astra'
THREAD='00000000-1111-2222-3333-444444444444'
PEER='00000000-1111-2222-3333-555555555555'
CATALOG={A:dict(binding='a'*64,token='b'*64),
         B:dict(binding='c'*64,token='d'*64)}


class RoutePolicyTests(unittest.TestCase):
 def setUp(self):
  self.space=tempfile.TemporaryDirectory()
  self.path=Path(self.space.name)/'route.json'
  self.gate=ReviewedRoute(self.path,CATALOG,A)
  self.gate.register_qualified_thread(THREAD)
 def tearDown(self):self.space.cleanup()
 def test_seeded_repeated_switches_and_stale_ticket(self):
  rng=random.Random(0xc0de115)
  for _ in range(80):
   old=self.gate.ready_snapshot()
   req=f'id-{rng.randrange(1<<48)}'
   other=B if old['route']==A else A
   with self.assertRaises(Rejected):self.gate.begin(req,PEER,old['route'],other)
   self.assertTrue(self.gate.begin(req,THREAD,old['route'],other))
   with self.assertRaises(Rejected):self.gate.ready_snapshot()
   with self.assertRaises(Rejected):self.gate.finish(req+'-wrong',True)
   new=self.gate.finish(req,True)
   self.assertEqual(new["epoch"],old["epoch"]+1)
   self.assertEqual(new["route"],other)
   with self.assertRaises(Rejected):self.gate.validate(old)
 def test_origin_rebind_rejected_after_cold(self):
  self.gate.begin((1,2),THREAD,A,B)
  self.gate.finish((1,2),True)
  cold=ReviewedRoute(self.path,CATALOG,A)
  self.assertEqual(cold.ready_snapshot()['route'],B)
  changed=dict(CATALOG)
  changed[B]=dict(binding='f'*64,token='e'*64)
  with self.assertRaises(Rejected):ReviewedRoute(self.path,changed,A)
 def test_native_failure_disarms_and_does_not_make_previous_body_authoritative(self):
  self.gate.begin('req',THREAD,A,B)
  with self.assertRaises(Rejected):self.gate.finish('req',False)
  with self.assertRaises(Rejected):self.gate.ready_snapshot()
  self.assertEqual(ReviewedRoute(self.path,CATALOG,A).ready_snapshot()['route'],A)
 def test_only_top_model_changed_and_no_payload_routing(self):
  b=b'{"input":[{"model":"unrelated"},9007199254740993123],"model":"aihub/Astra","temperature":0.00001}'
  out,old=pinned_body(b,B,CATALOG)
  self.assertEqual(old,A)
  self.assertEqual(out,b.replace(b'"aihub/Astra"',b'"shuaiapi/Astra"'))
  for suffix in (b'"previous_response_id":"origin-1"',b'"routing":{}',b'"Model":"aihub/Astra"',
                 b'"model":"shuaiapi/Astra"',b'"fallbacks":["aihub/Astra"]'):
   with self.assertRaises(Rejected):pinned_body(b'{"input":[],"model":"aihub/Astra",'+suffix+b'}',B,CATALOG)
 def test_sibling_same_settings_different_route_record(self):
  peer=ReviewedRoute(self.path.with_name('neighbor.json'),CATALOG,A)
  peer.register_qualified_thread(PEER)
  self.gate.begin('req',THREAD,A,B);self.gate.finish('req',True)
  self.assertEqual(peer.ready_snapshot()['route'],A)
  self.assertEqual(peer.ready_snapshot()['thread'],PEER)

if __name__=='__main__':unittest.main()
