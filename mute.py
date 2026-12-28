"""Generate a candidate Quasar config for this firmware without editing the original."""
import re,sys
from pathlib import Path
src=Path(sys.argv[1]).read_text()
def template(name):
    [value]=re.findall(r'"'+name+r'"\s*:\s*"([^"]+)"',src)
    return value
pipeline=template("MEDIA_PIPELINE").replace("{MEDIA_SINK}",template("MEDIA_SINK"))
assert pipeline.endswith(" ! {SINK}") and pipeline.count("{SINK}")==1
pipeline=pipeline.replace("{SINK}","volume name=midi_wiim_silence mute=true ! {SINK}")
out,n=re.subn(r'("TRACK(?::CACHE|:TMS)?"\s*:\s*\{\s*"gstPipeline"\s*:\s*")\{MEDIA_PIPELINE\}"',lambda m:m[1]+pipeline+'"',src)
assert n==3
Path(sys.argv[2]).write_text(out)
