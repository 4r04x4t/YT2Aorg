# A webes felület

[In English](web-interface.md)

A `yt2aorg serve` parancshoz webes felület tartozik, magyarul és angolul. A böngészőjében látja, hogy működik-e
a kiszolgáló, éppen mit csinál, és mit vár Öntől. Videókat adhat hozzá, követheti a várólistát, csatornákat
figyeltethet, és itt adhatja meg az archive.org-kulcsait is.

## Az első este

Két gépről van szó: az egyik a **kiszolgáló**, amelyen a YT2Aorg fut, a másik az **Ön gépe**, amelyen a
böngészője van. Ha a kettő ugyanaz, hagyja ki a 2. lépést.

### 1. Telepítse és indítsa el a kiszolgálót

Jelentkezzen be a kiszolgálóra a szokásos módon. Ha a kiszolgálónak éjjel-nappal dolgoznia kell, telepítse a
YT2Aorgot **szolgáltatásként**. Linuxon és FreeBSD-n egyetlen parancs mindent elvégez; előbb megmutatja, mit fog
tenni, és rákérdez:

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sudo sh -s -- --service
```

Ha root felhasználóként van bejelentkezve, és a gép nem ismeri a `sudo` parancsot, hagyja el ezt a szót itt és
lentebb is.

A szolgáltatás azonnal elindul, és a gép minden újraindítása után is. Amikor a telepítő a kulcsokat kéri,
kihagyhatja őket, és később az oldalon adhatja meg. A telepítés más módjai: [Getting started](getting-started.md)
és [Running a server](../deploy/server.md) (angolul).

**Ha csak ki szeretné próbálni**, telepítheti a programot csak saját magának, és kézzel is elindíthatja:

```bash
yt2aorg serve
```

Ez a kiszolgáló az ablak bezárásakor leáll. **Saját mappája van**: a kulcsai, a várólistája és a csatornái nem
kerülnek át egy később telepített szolgáltatáshoz, lásd:
[Kézzel indított kiszolgáló után szolgáltatás](#kezi-inditas-utan).

A kiszolgáló akkor is elindul, ha hiányoznak az archive.org-kulcsok, a yt-dlp, a Deno vagy az ffmpeg: ilyenkor a
várólista várakozik, a webes felület pedig megmutatja a teendőt.

### 2. Nyisson utat a saját gépéről a kiszolgálóhoz

A webes felület csak magán a kiszolgálón érhető el, így más nem férhet hozzá. A saját gépére egy
**SSH-alagút** hozza el. Nyisson egy új terminálablakot **a saját gépén** (Windows Terminal, a macOS Terminal
alkalmazása vagy bármelyik linuxos terminál), és futtassa ezt:

```bash
ssh -o ExitOnForwardFailure=yes -o ServerAliveInterval=30 -L 8091:127.0.0.1:8091 root@203.0.113.10
```

A `root@203.0.113.10` helyére azt írja, amivel a kiszolgálóra be szokott jelentkezni. Ezt a parancsot a
kiszolgáló is kiírja, gyakran már a helyes címmel.

Ez egy szokásos bejelentkezés. A `-L` utáni rész jelentése: „ami az én gépemen a 8091-es portot nyitja meg, az
a kiszolgáló 8091-es portjával beszél”. **Hagyja nyitva ezt az ablakot**, amíg a webes felületet használja.

**PuTTY** (régebbi Windows): a *Connection → SSH → Tunnels* oldalon a forrásport (*Source port*) legyen `8091`, a
cél (*Destination*) `127.0.0.1:8091`, nyomja meg az *Add* gombot, majd jelentkezzen be a szokásos módon.

### 3. Kérjen bejelentkezési hivatkozást

A 2. lépés ablakában most a kiszolgálón van. Ha a YT2Aorg szolgáltatásként fut, futtassa ott ezt:

```bash
sudo yt2aorg web login
```

Ha kézzel indította el a kiszolgálót, a `sudo` nem kell:

```bash
yt2aorg web login
```

A parancs kiír egy hivatkozást, amely **egyszer**, 10 percen belül használható. Nyissa meg a saját gépe
böngészőjében. A bejelentkezés 30 napig érvényes, de véget ér, ha 7 napig nem használja az oldalt.

Ha a Telegram-botot használja, helyette elküldheti neki a `/web` parancsot.

### 4. Fejezze be a beállítást

Az oldal megmutatja, mi hiányzik, és melyik parancs telepíti. A parancsokat a kiszolgálón futtassa, a 3. lépés
ablakában. Az oldal magától észreveszi, ha egy összetevő elkészült.

A várólista az archive.org-kulcsokra, a yt-dlp-re, az ffmpegre és egy letöltési mappára vár. Új telepítésnél a
Denóra is, mert a YouTube-hoz szükséges. A `streams: separate` beállítással nem kell ffmpeg. Amint minden
megvan, a várólista magától elindul. Hivatkozásokat hozzáadhat, amint a yt-dlp telepítve van; ezek a sorban
várakoznak.

## Hol adhatom meg az archive.org-kulcsokat?

A webes felületen itt: **Beállítások → archive.org-kulcsok**, vagy a beállítási oldal gombjával.

1. Jelentkezzen be itt: <https://archive.org/account/login>.
2. Nyissa meg ezt az oldalt: <https://archive.org/account/s3.php>. Egy *access key* (hozzáférési kulcs) és egy
   *secret key* (titkos kulcs) látható rajta. Ha még nincsenek, ott hozhatja létre őket.
3. Másolja mindkettőt az űrlapba, és nyomja meg az **Ellenőrzés és mentés** gombot.

A kiszolgáló megkérdezi az archive.org oldalt, hogy jók-e a kulcsok, elmenti őket, és azonnal használja is; nem
kell újraindítani. A fájl általában a `~/.config/internetarchive/ia.ini`, szolgáltatásnál a
`/var/lib/yt2aorg/ia.ini`, és csak a kiszolgáló saját felhasználója olvashatja. A webes felület le tudja cserélni a
kulcsokat, de megmutatni soha.

**Terminálban:** a `yt2aorg setup` annak a felhasználónak a kulcsait tárolja, aki futtatja. A szolgáltatást **nem**
éri el, akkor sem, ha root felhasználóként futtatja. Ha van telepített szolgáltatás, a `yt2aorg setup` figyelmeztet
erre, és kiírja azt a hosszabb parancsot, amely a szolgáltatás kulcsait állítja be.

<a id="bot-check"></a>

## Ha a webhely robotellenőrzést kér

A YouTube a bérelt kiszolgálók címeitől gyakran kéri annak igazolását, hogy nem robotok. Az oldalon ilyenkor ez
látható: „youtube.com: a webhely robotellenőrzést kért”. A kiszolgáló egy vagy több óráig nem küld kérést a
webhelynek, utána magától folytatja. A **Próbálkozás most** gomb előbb véget vet a várakozásnak.

Ha ez újra meg újra előfordul, a YouTube bejelentkezett felhasználót szeretne látni. Adja meg a kiszolgálónak **egy
böngésző bejelentkezését**. A program titkosítva tárolja, és csak akkor használja, ha a YouTube kéri:

1. Gondolja át, melyik fiókot használja. Akinél a fájl van, használhatja a fiókot, és a YouTube letilthatja az így
   használt fiókot. A legjobb egy csak erre a célra létrehozott fiók.
2. A saját gépén nyisson egy új privát ablakot, jelentkezzen be benne a YouTube-ra, majd ugyanazon a lapon nyissa
   meg ezt: <https://www.youtube.com/robots.txt>. Más privát lap ne legyen nyitva.
3. Mentse el a `youtube.com` sütijeit egy olyan böngészőbővítménnyel, amely *Netscape* formátumú fájlt
   (`cookies.txt`) készít. Ezután zárja be a privát ablakot, és ezt a bejelentkezést ne használja többé, különben a
   fájl érvénytelenné válik.
4. Másolja a fájlt a kiszolgálóra. Futtassa ezt a saját gépén, a fájl mappájában:

   ```bash
   scp cookies.txt root@203.0.113.10:
   ```

5. Jelentkezzen be a kiszolgálóra. Szolgáltatás esetén ott futtassa ezt:

   ```bash
   sudo runuser -u yt2aorg -- env HOME=/var/lib/yt2aorg YT2AORG_HOME=/var/lib/yt2aorg \
     yt2aorg sessions add - --site youtube.com < cookies.txt
   ```

   Ha kézzel indította a kiszolgálót, ezt futtassa: `yt2aorg sessions add cookies.txt --site youtube.com`.
6. Törölje a fájlt mindkét gépről: `rm cookies.txt`. Ezután nyomja meg az oldalon a **Próbálkozás most** gombot.

Ez a bejelentkezés annak a feladataihoz szolgál, aki a `yt2aorg web login` paranccsal lépett be. Ha a Telegram-bot
`/web` parancsával jött, a feladatai a Telegram-felhasználója bejelentkezéseit használják: küldje el a fájlt a
botnak, vagy írja a parancs végére a `--user` kapcsolót és a Telegram-azonosítóját. A részletek itt olvashatók:
[Videos that need a login](login-sessions.md) (angolul).

A `config.yaml` fájlban `cookies` néven is megadható egy fájl, ezt a program minden kéréshez használja. Ha a fájl nincs
ott, ahol a `config.yaml` szerint lennie kell, a kiszolgáló akkor is elindul, és a beállítási oldal kiírja a hiányzó
fájl elérési útját. Bejelentkezés helyett egy másik címet adó proxy is segíthet. A **Beállítások**, **Útvonalak a videós
oldalakhoz** oldal megmutatja a beállított útvonalakat, kipróbálja és ki-be kapcsolja őket; a beállításuk leírása:
[Routes](../config.md#routes) (angolul).

## Videók, amelyek nem mindenkinek szólnak

- **Korhatáros, vagy csak bejelentkezés után látható:** a feladat ezt írja ki: **Bejelentkezésre vár**. Az oldala
  megmutatja a teljes parancsot, amely elment egy bejelentkezést, és a feladat utána magától elindul.
- **Csak tagoknak, előfizetőknek szóló vagy privát:** a kiszolgáló kihagyja. Egy rendszergazda kérheti, hogy a program
  megőrizze őket a kiszolgálón, vagy közzétegye egy csatorna ilyen videóit, miután megerősítette, hogy a csatorna az
  övé, vagy engedélyt kapott az alkotótól. Ez parancssorban végezhető el, lásd:
  [Members-only, premium and private videos](login-sessions.md#members-only-premium-and-private-videos) (angolul). A
  webes felület e megerősítés nélkül sosem tesz közzé ilyen videót.

## Ha valami nem működik

| Mit lát? | Mit jelent? | Mit tegyen? |
|---|---|---|
| `command not found` | A YT2Aorg nincs telepítve, vagy a mappája nincs a `PATH` változóban | Ha még nem telepítette, végezze el az 1. lépést. Ha már telepítette, de csak saját magának, nem szolgáltatásként: a program itt van: `~/.local/bin/yt2aorg`. Futtassa ezt: `export PATH="$HOME/.local/bin:$PATH"`, vagy jelentkezzen ki és újra be. A `go install` után itt van: `~/go/bin/yt2aorg`; ezt írja a `yt2aorg` helyett |
| „A webhely nem érhető el” | Az alagút bezárult, vagy a kiszolgáló címét írta be | Futtassa újra a 2. lépés parancsát. A böngészőben a cím mindig `http://127.0.0.1:8091` |
| Az `ssh` üzenete: „Address already in use” | A saját gépén a 8091-es portot már más használja, talán egy korábbi alagút | Zárja be a korábbi ablakot. Vagy írjon előre másik számot: `-L 8092:127.0.0.1:8091`, és ugyanezt a számot írja a hivatkozásba is: `http://127.0.0.1:8092/login#t=…` |
| Az alagút ablakában ez jelenik meg: `channel 3: open failed: connect failed: Connection refused` | Az alagút működik, de a kiszolgáló nem fut | Indítsa el a kiszolgálót. Az oldal ezután magától folytatja, és az üzenetek megszűnnek |
| Az oldal szerint „A kiszolgáló nem válaszol” | A gép alvó állapota után az alagút többnyire megszakad | Futtassa újra ugyanazt a parancsot. Bejelentkezve marad, és az oldal magától folytatja |
| „Ez a bejelentkezési hivatkozás nem működik” | Minden hivatkozás egyszer és csak rövid ideig használható | Futtassa újra a `yt2aorg web login` parancsot |
| „A kiszolgáló nem tudta bejelentkeztetni” | Gyakran megtelt a lemez | Szabadítson fel helyet; az okot a kiszolgáló naplója nevezi meg |
| A `web login` szerint nem fut kiszolgáló | A kiszolgáló leállt, vagy másik felhasználó alatt fut | Indítsa el, vagy futtassa az üzenetben látható parancsot |
| A kiszolgáló újraindult, és az oldal eltűnt | A `yt2aorg serve` véget ér, ha bezárják az ablakát | Telepítse szolgáltatásként (1. lépés); ekkor magától elindul |
| „Az archive.org elutasított egy feltöltést: semmi sem megy oda, amíg Ön nem dönt” | A spamszűrő döntése mindent visszatart. Az élő adások felvétele folytatódik, és a felvételek a lemezen várakoznak | Kövesse [ezeket a lépéseket](../deploy/server.md#archiveorg-takes-an-upload-for-spam) (angolul). Az oldal megnevezi a feltöltést, a várakozó fájlokat és a parancsokat, és figyelmeztet, mielőtt betelne a lemez |
| „Megtelt a kiszolgáló lemeze” | A várólista vár, de a már letöltött videók feltöltése folytatódik | Szabadítson fel helyet, vagy [használjon másik lemezt a letöltésekhez](../deploy/server.md#downloads-on-another-disk) (angolul) |
| „Egy videó sem indul el: az archive.org spamszűrője elutasított egy feltöltést” | Minden további feltöltés ronthat a helyzeten, ezért a várólista Önre vár | Küldje el az archive.org válaszát az info@archive.org címre, majd próbálja újra vagy szakítsa meg azt a feladatot |
| Bármely más ok, amiért egy feladat vár vagy megállt | A feladat oldala megmondja az okot, a teendőt és azt, hogy mikor folytatódik | Lásd: [Miért áll le, és mikor folytatódik](why-it-stops.hu.md) |
| Eltűntek a kulcsok, a várólista és a csatornák | A szolgáltatásnak saját mappája van | Lásd [a következő részt](#kezi-inditas-utan) |

<a id="kezi-inditas-utan"></a>

## Kézzel indított kiszolgáló után szolgáltatás

Ha a kézzel indított kiszolgáló régebbi verzió, előbb olvassa el ezt: [Kiszolgáló frissítése](../deploy/upgrade.hu.md).

A szolgáltatás saját felhasználóként fut, saját mappával: `/var/lib/yt2aorg`. Az első megnyitáskor ezért üres
várólistát lát, csatornák nélkül, hiányzó kulcsokkal, és újra be kell jelentkeznie. Semmi sem veszett el: a régi
adatok a saját felhasználója mappájában maradtak, ez általában a `~/.local/share/yt2aorg`.

- **Kulcsok:** adja meg őket újra az oldalon.
- **Webhelyek bejelentkezései:** mentse el őket újra, mert csak a régi mappában lévő titkos kulccsal nyithatók meg.
- **Várólista és csatornák:** a telepítő a `--take-over` kapcsolóval [átveszi őket](../deploy/server-care.hu.md#átköltözés-régi-kiszolgálóról),
  az archive.org által elutasított feltöltésekkel együtt. Kézzel is átmásolhatja: várja meg, amíg nem fut feltöltés, majd állítsa le a
  Ctrl+C billentyűkkel a kézzel indított kiszolgálót. **Ez felülírja, ami a szolgáltatás várólistáján most van:**

  ```bash
  sudo systemctl stop yt2aorg
  sudo sh -c "rm -f /var/lib/yt2aorg/jobs.sqlite*; cp $HOME/.local/share/yt2aorg/jobs.sqlite* /var/lib/yt2aorg/; chown yt2aorg:yt2aorg /var/lib/yt2aorg/jobs.sqlite*"
  sudo systemctl start yt2aorg
  ```

  FreeBSD-n a `systemctl` sorok helyett `service yt2aorg stop` és `service yt2aorg start` kell.

- **Beállítások:** amit módosított, másolja át a `~/.config/yt2aorg/config.yaml` fájlból a
  `/var/lib/yt2aorg/config.yaml` fájlba.

Amíg a szolgáltatás fut, ne indítsa el kézzel a `yt2aorg serve` parancsot: az egy második kiszolgáló lenne, saját
várólistával és webes felület nélkül, mert a cím már foglalt.

## Telefonon

A telefonon nincs terminál az alagúthoz. Használjon olyan SSH-alkalmazást, amely portot is tud továbbítani, vagy
adjon a kiszolgálónak saját, HTTPS-sel védett címet:

1. Irányítson egy nevet, például az `archive.example.org` nevet a kiszolgálójára.
2. Futtasson a YT2Aorg előtt tanúsítvánnyal rendelkező fordított proxyt; a
   [Running a server](../deploy/server.md) oldalon Caddyhez és nginxhez is van példa.
3. Írja be ezt a két sort a `config.yaml` fájlba (a megnyitó parancs itt látható: **Beállítások → A kiszolgáló
   beállításai**), majd indítsa újra a kiszolgálót:

   ```yaml
   web:
     public_url: https://archive.example.org
   ```

A YT2Aorg HTTPS nélkül nem fogad kapcsolatot más gépekről, mert a bejelentkezés útközben olvasható lenne.

## Az oldalak

- **Áttekintés**: működik-e a várólista, mi igényel figyelmet és mi a teendő, mi fut éppen, mi készült el
  legutóbb, mennyi a szabad lemezterület, és hogyan áll az adatkeret.
- **Hozzáadás**: illesszen be hivatkozásokat, soronként egyet, legfeljebb 50-et, vagy válasszon egy
  szövegfájlt. Semmi sem töltődik le, amíg nem látta az előnézetet, és nem választott gyűjteményt. Az oldal
  megnevezi és kihagyja azokat a videókat, amelyek már fent vannak az archive.org oldalon. A hozzászólások és az
  adások csevegése is választható; kezdetben a kiszolgáló beállítása van kijelölve. Egyetlen videóhoz nem kell
  gyűjteményt megadni: az archive.org nyilvános gyűjteményébe kerül. Több videóhoz és csatornához meg kell nevezni
  egyet: a megőrzésre szánt videókhoz az `opensource_movies`, próbához a `test_collection` való (az archive.org a
  legtöbb elemét 30 nap után törli), saját gyűjteményt pedig kérésre hoz létre, ha már legalább 50 eleme van ott. A bot
  korlátai itt is érvényesek, például a `telegram.max_queued_jobs`; lásd: [Configuration](../config.md)
  (angolul).
- **Várólista**: ami fut és ami utána következik, minden, ami Önre vár, és az előzmények. Az elakadt vagy
  bejelentkezésre váró feladat megmondja, mi a baj és mi a teendő. A befejezett feladat oldalán látható, hány
  hozzászólás és csevegőüzenet van az elemben, mi hiányzik, és miért; a korábbi verziók ezt nem jegyezték fel.
- **Csatornák**: a kiszolgáló figyeli ezeknek a csatornáknak az új videóit, és magától archiválja őket. Twitch-csatornánál
  az oldal azt is megmutatja, mikor törli a Twitch a legrégebbi adást, és melyek nagyobbak a napi korlátnál.
  Részletek: [Watched channels](channels.md) (angolul).
- **Beállítások**: nyelv, kulcsok, telepített eszközök, bejelentkezett eszközök, valamint a kiszolgáló éppen
  érvényes beállításai. Ezeket a [`config.yaml`](../config.md) fájlban lehet módosítani.

Az oldal billentyűzettel és képernyőolvasóval is használható, követi a rendszer világos vagy sötét beállítását, és
semmit sem tölt be más webhelyekről.

## A biztonságról

- A bejelentkezési hivatkozás olyan, mint egy kulcs: ne adja tovább. Ha egy hivatkozás „nem működik”, pedig Ön
  még nem használta, lehet, hogy valaki más igen. Jelentkezzen be egy újjal, és válassza ezt: **Beállítások →
  Kijelentkezés mindenhol**.
- Az archivált videók **nyilvánosak**. Csak olyat adjon hozzá, amit megoszthat.
- Az alagutat csak olyan gépen használja, amelynek a felhasználóiban megbízik. A böngészők nem különítik el a
  `127.0.0.1` portjait: egy másik program, amelyet ott futtat, és ugyanabban a böngészőben nyit meg, megkaphatja
  ennek az oldalnak a bejelentkezését. Ugyanez igaz a kiszolgáló egy másik felhasználójára, ha elfoglalja a
  8091-es portot, amíg a YT2Aorg áll. Az ilyen program olyasmit is hagyhat a böngészőjében, ami a YT2Aorg
  visszatérése után is működik, és elolvassa, amit beír, az archive.org-kulcsokat is; ezt egy új bejelentkezés nem
  távolítja el. Ha mások is be tudnak jelentkezni a kiszolgálóra, vagy használják a gépét, állítson be `public_url`
  címet HTTPS-sel; ott egyik sem lehetséges. Ha arra gyanakszik, hogy ez megtörtént, törölje a böngészőben a
  `127.0.0.1` webhelyadatait, vagy használjon másik böngészőt, és hozzon létre új kulcsokat az archive.org oldalon.
- Akinek rendszergazdai hozzáférése van a kiszolgálóhoz, bármikor létrehozhat bejelentkezési hivatkozást.

A webes felület kikapcsolásához írja ezt a `config.yaml` fájlba, és indítsa újra a kiszolgálót:

```yaml
web:
  enabled: false
```
