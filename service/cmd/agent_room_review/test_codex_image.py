import tempfile
import unittest
from pathlib import Path
import codex_image as ci


class NativeResult(unittest.TestCase):
    def setUp(self):
        t=tempfile.TemporaryDirectory()
        self.addCleanup(t.cleanup)
        self.root=Path(t.name)
        self.session="abcd-1234"
        self.folder=self.root/self.session
        self.folder.mkdir()
        self.file=self.folder/"ig_test.png"
        self.file.write_bytes(b"image")
        self.events=[dict(type="thread.started",thread_id=self.session),
                     dict(type="item.started",item=dict(type="tool_call",tool="image_generation",id="a")),
                     dict(type="item.completed",item=dict(type="tool_call",tool="image_generation",id="a")),
                     dict(type="turn.completed")]

    def test_accept_exactly_one_real_output(self):
        self.assertEqual(ci.locate(self.root,self.events),self.file)
        for events in (self.events[:-1],self.events[1:],self.events[:1]+self.events[2:],
                       self.events[:2]+self.events[1:],self.events[:1]+self.events[1:2]+self.events[3:]):
            with self.assertRaises(ValueError):
                ci.locate(self.root,events)

    def test_untrusted_output_locations_or_duplicate(self):
        (self.folder/"ig_other.png").write_bytes(b"image")
        with self.assertRaises(ValueError):
            ci.locate(self.root,self.events)
        self.events[0]["thread_id"]="../etc"
        with self.assertRaises(ValueError):
            ci.locate(self.root,self.events)

    def test_swapped_claim_or_turn_not_accepted(self):
        from harness import write,digest
        from whitebox import encode
        row = dict(id="B",whitebox_sha256="abc",job_sha256="123")
        log = self.root/"B-events.jsonl"
        log.write_bytes(b"".join(encode(e)+b"\n" for e in self.events))
        write(self.root/"B-claim.json",dict(row,state="claimed",engine="codex-imagegen"))
        receipt = dict(row,engine="codex-imagegen",events_sha256=digest(log),thread=self.session)
        ci.verify(self.root,row,receipt)
        with self.assertRaises(ValueError):
            ci.verify(self.root,row,dict(receipt,thread="other"))
        log.write_bytes(log.read_bytes()+b" ")
        with self.assertRaises(ValueError):
            ci.verify(self.root,row,receipt)


    def test_receipt_reference_hash_is_reverified(self):
        from harness import digest,write
        from whitebox import encode
        row = dict(id="R",whitebox_sha256="abc",job_sha256="123")
        log = self.root/"R-events.jsonl"
        log.write_bytes(b"".join(encode(e)+b"\n" for e in self.events))
        import struct
        ref = self.root/"ref.png"
        ref.write_bytes(b"\x89PNG\r\n\x1a\n"+struct.pack(">I",13)+b"IHDR"+struct.pack(">II",400,300))
        refs = [dict(file="ref.png",sha256=digest(ref))]
        write(self.root/"R-claim.json",dict(row,state="claimed",engine="codex-imagegen",references=refs))
        receipt = dict(row,engine="codex-imagegen",events_sha256=digest(log),thread=self.session,references=refs)
        ci.verify(self.root,row,receipt)
        with self.assertRaises(ValueError):
            ci.verify(self.root,row,dict(receipt,references=[]))
        ref.write_bytes(ref.read_bytes()+b"changed")
        with self.assertRaises(ValueError):
            ci.verify(self.root,row,receipt)

    def test_native_round_trip_reserves_exact_source_once(self):
        from unittest.mock import patch
        from harness import digest,write
        from whitebox import encode,sha
        import os,struct
        def png(s):
            return b"\x89PNG\r\n\x1a\n"+struct.pack(">I",13)+b"IHDR"+struct.pack(">II",400,300)+s
        (self.root/"generated_images").mkdir()
        self.file.write_bytes(png(b"output"))
        self.folder.rename(self.root/"generated_images"/self.session)
        ref=self.root/"X.png"
        ref.write_bytes(png(b"input"))
        job=dict(id="X",whitebox="X.png",prompt="keep geometry")
        row=dict(id="X",whitebox_sha256=digest(ref),job_sha256=sha(encode(job)))
        def run(cmd,**kw):
            self.assertEqual(Path(cmd[cmd.index("-i")+1]).read_bytes(),ref.read_bytes())
            self.assertIn(b"keep geometry",kw["input"])
            kw["stdout"].write(b"".join(encode(e)+b"\n" for e in self.events))
        with patch.dict(os.environ,{"CODEX_HOME":str(self.root)}),patch("codex_image.subprocess.run",side_effect=run) as execute:
            result=ci.generate(self.root,row,job)
            self.assertEqual(result["output_sha256"],sha(png(b"output")))
            ci.verify(self.root,row,result)
            with self.assertRaises(ValueError):
                ci.generate(self.root,row,job)
            execute.assert_called_once()
