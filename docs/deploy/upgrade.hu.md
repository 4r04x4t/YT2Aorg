# Kiszolgáló frissítése

[In English](upgrade.md)

Ez az oldal olyan kiszolgálóhoz készült, amelyen a YT2Aorg egy **régebbi verziója** fut, és amelyet Ön indított el: kézzel a
`yt2aorg serve` paranccsal, vagy a `systemd-run` paranccsal, ideiglenes egységként. A telepített szolgáltatásról
[lentebb](#ha-telepített-szolgáltatásként-fut) olvashat.

Két szabály mindennél fontosabb:

1. **Nem futhat feltöltés, amikor leállítja a régi kiszolgálót.** A régebbi verzió nem jegyzi fel, mit küldött már el. A
   félbeszakadt feltöltés után befejezetlen elem marad, és Önnek kell kézzel megmondania az új verziónak, hogy az az Öné.
2. **A régi és az új programot soha ne használja egyszerre ugyanazokkal az adatokkal.** Az új program az első indításakor
   átalakítja a feladatok adatbázisát, akkor is, ha csak a `yt2aorg jobs list` parancsot futtatja vele. A régi program
   utána már nem tudja megnyitni.

## Mennyi ideig áll a várólista?

| | |
|---|---|
| Az új program letöltése ([2. lépés](#2-töltse-le-az-új-programot)) | 5–15 perc. A régi kiszolgáló közben dolgozik |
| Várakozás a megfelelő pillanatra ([3. lépés](#3-várja-meg-amíg-nem-fut-feltöltés-majd-állítsa-le-a-kiszolgálót)) | amíg az éppen futó videó feltöltése be nem fejeződik. A régi kiszolgáló közben dolgozik |
| **A leállítástól az új indításig** (3–6. lépés) | **néhány perc** |
| Az adatbázis átalakítása | kevesebb mint egy másodperc, 5000 feladattal is |

A várólista utána magától, ugyanabban a sorrendben folytatódik. A robotellenőrzés utáni szünet megmarad. A félbeszakadt
letöltés elölről kezdődik. Semmi sem kerül fel kétszer.

## Mi változik?

- **A feladatok adatbázisa új formátumot kap** (a 4-es verzióból 15-ös lesz). Minden feladat és csatorna megmarad. A YT2Aorg
  előtte elment és ellenőriz egy másolatot `jobs.sqlite.v4.bak` néven, ugyanabban a mappában. Jó másolat nélkül nem indul el.
- **A kiszolgálónak [webes felülete](../user/web-interface.hu.md) van** a `127.0.0.1:8091` címen, amelyet csak maga a
  kiszolgáló ér el. Ha ezt a portot más program használja, a kiszolgáló webes felület nélkül fut, és ezt ki is írja. A
  kikapcsolásához írja ezt a `config.yaml` fájlba: `web.enabled: false`.
- **A program több videót archivál.** Már nem utasítja el a nem listázott videókat, és azokat sem, amelyeknél a webhely nem
  mondja meg, ki nézheti meg őket. A korhatáros videókhoz [elmenthet egy bejelentkezést](../user/login-sessions.md)
  (angolul).
- **Az `include_members_only` már semmit sem dönt el**, sem a `config.yaml` fájlban, sem az `archive` parancs
  kapcsolójaként. A csak tagoknak szóló videókat a program kihagyja, amíg egy rendszergazda
  [másként nem dönt](../user/login-sessions.md#members-only-premium-and-private-videos) egy csatornáról. A közzétételükhöz
  megerősítés kell.
- **A `yt2aorg channels add` már nem módosítja azt a csatornát, amelyet a kiszolgáló figyel.** A parancsfájljaiban a
  `yt2aorg channels set` parancsot használja.
- **Ha az archive.org spamnek minősít egy feltöltést, minden feltöltés áll**, amíg Ön nem dönt róla; ez a frissítés
  előtt eltárolt elutasításra is igaz. Az élő adások felvétele folytatódik, és a felvételek a lemezen várakoznak. A
  `yt2aorg jobs list` megnevezi a feltöltést; a [teendők](server.md#archiveorg-takes-an-upload-for-spam) angolul
  olvashatók.
- **Azok a feltöltések, amelyeket a régi verzió „503 SlowDown” válasz után feladott, `blocked` állapotba kerülnek**
  `archive_refused` okkal. Csak az Ön `yt2aorg jobs retry` parancsa küldi el őket újra. A régi verzió nem mindig őrizte
  meg a teljes választ, ezért lehet köztük olyan, amelyet az archive.org spamnek minősített. Az új verzió ezt nem
  tudhatja, és folytatja a többi videót. Ha az archive.org azt közölte, hogy spamnek tartja a feltöltéseit, várja meg a
  válaszát, mielőtt új videókat ad hozzá.
- A hozzászólások és az adások csevegése továbbra is csak akkor kerül az elembe, ha
  [bekapcsolja](../user/comments-and-chat.md) (angolul).

A `config.yaml` fájlja módosítás nélkül használható. A teljes lista a [változásnaplóban](../../CHANGELOG.md) van (angolul).

## 1. Nézze meg, hogyan fut a kiszolgáló

Jelentkezzen be a kiszolgálóra azzal a felhasználóval, amelyik elindította. A `yt2aorg serve` első sorai megnevezik a
mappáját: `Data: …`.

**Ideiglenes egység:** keresse meg a nevét, és mentse el a leírását, mert a leállításkor eltűnik:

```bash
umask 077
systemctl list-units --all 'yt2aorg*'
systemctl cat NAME.service | tee "$HOME/yt2aorg-unit.txt"
```

A `NAME` helyére itt és lentebb is a listában látható nevet írja. Az `ExecStart=` sor a programot mutatja, az `Environment=`
sorok a beállításait. Ha a lista üres, az egység talán a saját felhasználójához tartozik: ekkor ezen az oldalon mindenhol írja
oda a `--user` kapcsolót a `systemctl`, a `systemd-run` és a `journalctl` után, és hagyja el előlük a `sudo` szót.

Ha a kiszolgáló a `YT2AORG_HOME` változóval fut, állítsa be ugyanezt a mappát a saját ablakában is. Az oldal minden
parancsának szüksége van rá, különben máshol, egy üres várólistával dolgozik:

```bash
export YT2AORG_HOME=/root/yt2aorg-home
```

A `YT2AORG_HOME` nélkül az adatok a `~/.local/share/yt2aorg`, a beállítások a `~/.config/yt2aorg` mappában vannak.

Ennek a parancsnak az ismert feladatait kell mutatnia:

```bash
yt2aorg jobs list
```

Ha a gép nem találja a `yt2aorg` parancsot, vagy nem azt találja meg, amelyik a kiszolgálón fut (a `command -v yt2aorg`
mutatja meg, melyik az), itt és lentebb is a megfelelő program teljes elérési útját írja be.

## 2. Töltse le az új programot

Ez a parancs saját mappába teszi, és semmi mást nem módosít. Amíg nincs kiadás, forráskódból készül a program; ehhez 1,5 GB
szabad lemezterület és 900 MB szabad memória kell:

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sh -s -- --no-setup --bin-dir "$HOME/yt2aorg-new"
```

A végén kipróbálható parancsokat sorol fel. **Ezeket még ne futtassa.** Amíg a régi kiszolgáló fut, az új programmal csak ez a
két parancs biztonságos:

```bash
"$HOME/yt2aorg-new/yt2aorg" version
"$HOME/yt2aorg-new/yt2aorg" check
```

## 3. Várja meg, amíg nem fut feltöltés, majd állítsa le a kiszolgálót

Várja meg az éppen rögzített élő adás végét is, és a más ablakokban futó `yt2aorg archive` parancsokat is.

**Ideiglenes egység.** Ez a parancs megvárja a két feltöltés közötti pillanatot, és akkor állítja le a kiszolgálót. Ez
annyi ideig is tarthat, mint egy videó feltöltése. Ha újra meg újra hibát ír ki, nyomja meg a Ctrl+C billentyűket, és
térjen vissza az 1. lépéshez:

```bash
until yt2aorg jobs list --lang en --state uploading,verifying | grep -q 'No jobs'; do sleep 2; done; sudo systemctl stop NAME.service
```

**Kézzel indított kiszolgáló.** Egy második ablakban keresse meg a kiszolgáló számát. Ez az első szám abban a sorban,
amelynek a végén `serve` áll:

```bash
pgrep -af 'yt2aorg.* serve'
```

Írja be a `NUMBER` helyére. Ez a parancs megvárja ugyanazt a pillanatot, és akkor úgy állítja le a kiszolgálót, mint a
Ctrl+C. Ne Ön nyomja meg a Ctrl+C billentyűket a másik ablakban: mire odaér, elkezdődhet a következő feltöltés.

```bash
until yt2aorg jobs list --lang en --state uploading,verifying | grep -q 'No jobs'; do sleep 2; done; kill -INT NUMBER
```

**Ezután nézze meg, nem szakadt-e meg mégis egy feltöltés.** A leállított feladat visszakerül a sorba, ezért az állapotából
ez nem látszik. Ez a parancs felsorol minden várakozó feladatot, amelynek már megvolt az eleme, az elem címével együtt:

```bash
for id in $(yt2aorg jobs list --lang en --state queued --limit 200 | grep -oE '^[0-9a-f]{32}'); do
  yt2aorg jobs show --lang en "$id" | sed -n "s|^Identifier: \(..*\)|$id  https://archive.org/details/\1|p"
done
```

Ha egy sort sem ír ki, semmi sem szakadt meg. Különben jegyezze fel a sorokat, és nyissa meg a címeket:

- *Az oldal nem létezik, vagy teljes videó van rajta.* Nincs teendője.
- *Az elem megvan, de a videó hiányzik belőle.* A feltöltés megszakadt. A frissítés után ez a feladat elakad, mert a régi
  változat nem jegyezte fel, hogy az elem az Öné. Engedje meg neki, hogy befejezze:
  `yt2aorg jobs retry --item-is-mine <a feladat azonosítója>`

## 4. Készítsen biztonsági mentést

A mentésben benne vannak a beállításai és a feladatai, esetleg tokenek és bejelentkezések is, ezért ne adja oda senkinek. A
`YT2AORG_HOME` változóval:

```bash
umask 077
tar -C "$YT2AORG_HOME" --exclude=./work -czf "$HOME/yt2aorg-backup.tar.gz" .
```

Nélküle:

```bash
umask 077
tar -C "$HOME" -czf "$HOME/yt2aorg-backup.tar.gz" .local/share/yt2aorg .config/yt2aorg
```

Az archive.org-kulcsai többnyire külön mappában vannak. Ez a parancs azokat is elmenti; ha azt írja ki, hogy a fájl nem
létezik, akkor a kulcsok a kiszolgáló környezeti változóiban vannak, és nincs mit menteni:

```bash
tar -C "$HOME" -czf "$HOME/yt2aorg-keys-backup.tar.gz" .config/internetarchive/ia.ini
```

A `work` mappa kimarad, mert csak a feldolgozás alatt álló videók vannak benne. Ne törölje: lehet benne olyan felvétel, amely
még nincs feltöltve.

## 5. Cserélje ki a programot

A régi program `yt2aorg.old` néven megmarad az új mellett. Az utolsó sor frissíti a yt-dlp-t és a Denót:

```bash
OLD=$(command -v yt2aorg)
mv "$OLD" "$OLD.old"
cp -p "$HOME/yt2aorg-new/yt2aorg" "$OLD"
yt2aorg version
yt2aorg setup --skip-keys
```

Az `OLD` az a program legyen, amelyik a kiszolgálón fut. Ha az első sor nem talál semmit, vagy másikat talál, az `OLD=` után
írja be a helyes elérési utat. Ha oda nem írhat, tegyen `sudo` szót az `mv` és a `cp` elé.

## 6. Indítsa el újra a kiszolgálót

**Kézzel:**

```bash
yt2aorg serve
```

**Ideiglenes egységként.** A `yt2aorg-unit.txt` minden `Environment=` sorából legyen egy-egy `--setenv` kapcsoló:

```bash
sudo systemd-run --collect --unit=NAME --setenv=HOME="$HOME" --setenv=YT2AORG_HOME="$YT2AORG_HOME" "$(command -v yt2aorg)" serve
journalctl -u NAME.service -n 40
```

Ezután nézze meg, megvan-e minden:

- A kiszolgáló minden szükséges összetevőnél `OK` jelzést ír ki, a naplóban pedig megjelenik ez: `server ready`. Ha ehelyett
  ez áll ott: `server waits for its setup`, a `FAIL` jelzésű sorok megnevezik, mi hiányzik, és melyik parancs segít.
- A `yt2aorg jobs list` a feladatok számával kezdődik, és ezek ugyanazok, mint korábban.
- A `yt2aorg channels list` felsorolja a csatornáit.
- Az adatok mappájában ott van a `jobs.sqlite.v4.bak`.
- A `yt2aorg web login` kiírja a webes felület hivatkozását.

Az ideiglenes egység a gép újraindítása után nincs többé. Ha a kiszolgálónak éjjel-nappal dolgoznia kell, a sikeres frissítés
után [tegye szolgáltatássá](#innen-a-szolgáltatásig).

## 7. Teendők a frissítés után

- **Az elakadt feladatok nem indulnak el maguktól.** A `yt2aorg jobs list --state blocked` sorolja fel őket, az okot a
  `yt2aorg jobs show <feladatazonosító>` mutatja meg:

  | Error kind (a hiba fajtája) | Teendő |
  |---|---|
  | `access_unverified` | `yt2aorg jobs retry <feladatazonosító>`. Az új verzió több olyan videót ismer fel, amelyet mindenki megnézhet |
  | `age_restricted` | [Mentsen el egy bejelentkezést](../user/login-sessions.md) (angolul), majd: `yt2aorg jobs retry <feladatazonosító>` |
  | `archive_refused` | Az archive.org még a frissítés előtt utasította el ezt a feltöltést. Először kérdezze meg az info@archive.org címen; utána a `yt2aorg jobs retry <feladatazonosító>` még egyszer elküldi |
  | `item_ownership_unverified` | Félbeszakadt feltöltés, vagy valaki más eleme. Nyissa meg az elemet. Ha az Öné: `yt2aorg jobs retry --item-is-mine <feladatazonosító>`. Ha nem: `yt2aorg jobs cancel <feladatazonosító>` |

- **A korábbi verzióval figyelt Twitch-csatornák** `site-…` néven szerepelnek a listában. Távolítsa el, majd
  [adja hozzá újra](../user/twitch.md#watch-a-channel) (angolul) őket, hogy a program Twitch-csatornaként kezelje őket.
- **Régi videómappák.** Ha a naplóban ez áll: `files of an earlier run stay in the work directory`, törölje a megnevezett
  mappákat, amikor más yt2aorg nem fut.
- Ha minden működik, a `yt2aorg-new` mappa törölhető. A mentést és a `jobs.sqlite.v4.bak` fájlt őrizze meg néhány hétig.

## Vissza a régi verzióhoz

Visszatérhet a régi verzióhoz. Ekkor a frissítés pillanatában mentett feladatlista érvényes: az azóta hozzáadott feladatok,
csatornák és bejelentkezések hiányoznak belőle. Az azóta archivált videókat a program megtalálja az archive.org oldalon, és
kihagyja őket.

1. Várja meg, amíg nem fut feltöltés, és állítsa le a kiszolgálót a
   [3. lépés](#3-várja-meg-amíg-nem-fut-feltöltés-majd-állítsa-le-a-kiszolgálót) szerint.
2. Tegye vissza a régi programot és a régi feladatlistát. `YT2AORG_HOME` nélkül az első sorba ezt írja:
   `cd "$HOME/.local/share/yt2aorg"`.

   ```bash
   cd "$YT2AORG_HOME"
   rm -f jobs.sqlite jobs.sqlite-wal jobs.sqlite-shm
   mv jobs.sqlite.v4.bak jobs.sqlite
   OLD=$(command -v yt2aorg)
   mv "$OLD.old" "$OLD"
   ```

   A következő frissítés új másolatot készít. Ha akkor még van ott egy `jobs.sqlite.v4.bak` más feladatokkal, az is
   megmarad: a nevébe a készítésének ideje kerül.
3. Ha azóta módosította a `config.yaml` fájlt, vegye elő a régit a mentésből. A régi verzió elutasítja a fájlt, ha számára
   ismeretlen nevek vannak benne, például `web`, `twitch` vagy `threads.live`.
4. Indítsa el a kiszolgálót úgy, mint korábban.

**A régi program nem jegyzi meg, mit utasított el az archive.org.** Az érintett feladatok ismét `failed` állapotúak. Ott ne
indítsa újra őket, és ne küldje el újra a linkjüket, különben a program még egyszer feltölti őket.

Ha a régi program ezt írja ki: `job database version 15 is newer than this binary supports`, kimaradt a második lépés.

## Ha telepített szolgáltatásként fut

A telepítő mindezt elvégzi, csak a megfelelő pillanatot nem találja meg. Várja meg, amíg nem fut feltöltés; az
[install-script.md](install-script.md#commands-for-the-service) oldal (angolul) megmutatja, hogyan futtathatja a `jobs list`
parancsot a szolgáltatás nevében. Ezután állítsa le a szolgáltatást, mentse el a mappáját, és futtassa újra a telepítőt:

```bash
sudo systemctl stop yt2aorg
sudo tar -C /var/lib/yt2aorg --exclude=./work -czf /root/yt2aorg-backup.tar.gz .
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sudo sh -s -- --service
```

A várólista addig áll, amíg a program elkészül, ez 5–15 perc. A telepítő a végén elindítja a szolgáltatást.

## Innen a szolgáltatásig

A szolgáltatásnak saját fiókja és saját mappája van, ezért üres várólistával kezd. A telepítését, valamint a kulcsok, a
beállítások, a feladatok és a csatornák átvitelét
[a webes felület útmutatója](../user/web-interface.hu.md#kezi-inditas-utan) írja le. Az ottani parancsok a
`$HOME/.local/share/yt2aorg` mappából másolnak; ha a kiszolgálója a `YT2AORG_HOME` változót használta, azt a mappát írja a
helyére. Akkor végezze el, amikor sem feltöltés, sem felvétel nem fut, és utána ne indítsa el újra a régi kiszolgálót.
