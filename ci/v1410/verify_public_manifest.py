"""Anonymous GHCR index and both child digest verification, no credential output."""
import hashlib, json, urllib.parse, urllib.request

repo = 'thingspanel/thingspanel-connector-rct-power-local'
index_pin = 'sha256:131547032fc9dd3c81d83f2b7897ed71937ac40c09664804bf513187b0b2df42'
expected = {
    'amd64': ('sha256:21f99d88db128ca09eeb5db923db3b35fbe71e6cef6938c6b0cb11b4cdfa405e','sha256:91c8ed0690308e43b1bea39ad959ea6c553a1455e83622608fb42d7b5dd9294c'),
    'arm64': ('sha256:834c08409973febd02d4244b6ae0d8df3e5ded4418f091b68de15c8ab078cf54','sha256:4e6c773ccc5f07fedffd91740e4cd5bc9819581ee0d30c8a6a2f35e39ddaa4ab'),
}
class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self,*args,**kwargs):
        raise ValueError('unexpected registry redirect')
opener=urllib.request.build_opener(NoRedirect)
query=urllib.parse.urlencode({'service':'ghcr.io','scope':'repository:'+repo+':pull'})
with opener.open('https://ghcr.io/token?'+query,timeout=30) as response:
    token=json.load(response)['token']
def manifest(digest):
    request=urllib.request.Request(f'https://ghcr.io/v2/{repo}/manifests/{digest}',headers={
        'Authorization':'Bearer '+token,
        'Accept': 'application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.docker.distribution.manifest.v2+json',
    })
    with opener.open(request,timeout=30) as response: content=response.read()
    assert 'sha256:'+hashlib.sha256(content).hexdigest()==digest
    return json.loads(content)
index=manifest(index_pin)
for arch,(child,config) in expected.items():
    match=[m for m in index['manifests'] if m.get('platform',{}).get('architecture')==arch and m.get('platform',{}).get('os')=='linux']
    assert len(match)==1 and match[0]['digest']==child
    assert manifest(child)['config']['digest']==config
    print('PASS public linux/'+arch+' child manifest and config pin')
