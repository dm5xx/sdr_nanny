// The real window against the real engine with simulated receivers. SDR_NANNY_ENGINE names the engine.
// SDR_NANNY_SHOTS=<folder> also saves pictures of the pages.
#include <QApplication>
#include <QComboBox>
#include <QGridLayout>
#include <QLineEdit>
#include <QSettings>
#include <QSignalSpy>
#include <QStyleFactory>
#include <QStandardPaths>
#include <QTcpServer>
#include <QScopeGuard>
#include <QTcpSocket>
#include <QTemporaryDir>
#include <QTest>

#include "mainwindow.h"
#include "theme.h"

class TestApp : public QObject {
    Q_OBJECT
    QTemporaryDir dir;

    QString conf() const { return dir.filePath("sdr-nanny.conf"); }
    void write(const QByteArray &text) {
        QFile f(conf());
        QVERIFY(f.open(QIODevice::WriteOnly));
        f.write(text);
    }
    QByteArray read() {
        QFile f(conf());
        return f.open(QIODevice::ReadOnly) ? f.readAll() : QByteArray();
    }
    QStringList args() const { return {"-sim", "-config", conf(), "-ip", "127.0.0.1", "-port", port, "-web", ""}; }
    static QString pill(MainWindow &w) {
        for (auto p : w.findChildren<Pill *>())
            if (p->height() == 28 || p->sizeHint().height() == 28)
                return p->text();
        return {};
    }
    static QPushButton *button(QWidget &w, const QString &text) {
        for (auto b : w.findChildren<QPushButton *>())
            if (b->text() == text)
                return b;
        return nullptr;
    }
    static void shot(QWidget &w, const QString &name) {
        if (const auto d = qEnvironmentVariable("SDR_NANNY_SHOTS"); !d.isEmpty()) {
            QTest::qWait(300);
            QVERIFY(w.grab().save(d + "/" + name + ".png"));
        }
    }
    static void end(MainWindow &w) {
        w.ask = [](const QString &) { return true; };
        w.close();
        QTRY_VERIFY_WITH_TIMEOUT(!w.isVisible(), 12000);
    }
    QString port;

private slots:
    void init() {
        QTcpServer s;
        QVERIFY(s.listen(QHostAddress::LocalHost));
        port = QString::number(s.serverPort());
    }

    void formats() {
        QCOMPARE(frequency(14074000), "14.074,000 kHz");
        QCOMPARE(frequency(475200.4), "475,200 kHz");
        QCOMPARE(frequency(1999999.6), "2.000,000 kHz");
        QCOMPARE(sUnits(-73, 14e6), "S9");
        QCOMPARE(sUnits(-53, 14e6), "S9+20");
        QCOMPARE(sUnits(-79, 7e6), "S8");
        QCOMPARE(sUnits(-150, 7e6), "S0");
        QCOMPARE(sUnits(-93, 50e6), "S9");
    }

    // A slider that gets the focus back unnoticed would turn up a transmitter with the next key.
    void changingThePageLeavesTheSliders() {
        write("");
        MainWindow w(args());
        w.show();
        Slider *slider = nullptr;
        const auto find = [&] {
            for (auto s : w.findChildren<Slider *>())
                if (s->accessibleName() == "Verstärkung in dB" && s->isVisible())
                    slider = s;
            return slider;
        };
        QTRY_VERIFY_WITH_TIMEOUT(find(), 10000);
        for (const bool mouse : {true, false}) {
            slider->setFocus();
            QCOMPARE(w.focusWidget(), slider);
            for (const auto &[page, name] : {std::pair{MainWindow::Map, "Weltkarte"}, std::pair{MainWindow::Home, "Übersicht"}})
                mouse ? QTest::mouseClick(button(w, name), Qt::LeftButton) : w.open(page);
            QVERIFY(slider->isVisible());
            QVERIFY(!qobject_cast<QSlider *>(w.focusWidget()));
        }
        end(w);
    }

    void looksLikeCaesar() {
        QVERIFY(!QImage(":/logo.png").isNull());
        QVERIFY(qApp->palette().color(QPalette::Window).lightness() < 60);
        write("");
        MainWindow w(args());
        w.show();
        w.resize(w.minimumSize()); // the header must fit even here
        const auto header = w.findChild<QFrame *>("header");
        QVERIFY(header && w.findChild<Logo *>("logo"));
        QTRY_VERIFY_WITH_TIMEOUT(button(w, "Protokoll")->isVisible(), 5000);
        QCOMPARE(w.width(), w.minimumWidth());
        for (auto p : header->findChildren<QWidget *>())
            QVERIFY2(header->rect().contains(p->geometry()) && p->width() >= p->sizeHint().width(), qPrintable(p->accessibleName()));
        const char *const shots[] = {"home", "devices", "map", "aether", "settings", "log"};
        for (int i = MainWindow::Home; i <= MainWindow::Log; i++) {
            w.open(i);
            shot(w, shots[i]);
        }
        end(w);
    }

    void receivesAndSetsGain() {
        write("");
        MainWindow w(args());
        w.show();
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 20000);
        auto card = w.findChild<SourceCard *>();
        QVERIFY(card);
        auto slider = card->findChild<QSlider *>();
        auto automatic = card->findChild<Toggle *>();
        QVERIFY(automatic->isChecked());
        shot(w, "overview");
        slider->setValue(7);
        QTest::qWait(2500); // longer than the page holds the user's value: now it comes from the engine
        QCOMPARE(slider->value(), 7);
        QVERIFY(!automatic->isChecked());
        automatic->click();
        QTest::qWait(2500);
        QVERIFY(automatic->isChecked());
        end(w);
    }

    // A client opens a slice the way AetherSDR does.
    void showsSlices() {
        write("sdrplay-on = true\n");
        MainWindow w(args());
        w.show();
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 20000);
        const auto receiving = [&] {
            int n = 0;
            for (auto card : w.findChildren<SourceCard *>())
                for (auto p : card->findChildren<Pill *>())
                    n += p->text() == "Empfang";
            return n;
        };
        QTRY_COMPARE_WITH_TIMEOUT(receiving(), 2, 20000); // "Bereit" is said with the first one
        QTcpSocket c;
        c.connectToHost("127.0.0.1", port.toUShort());
        QVERIFY(c.waitForConnected(3000));
        QByteArray got;
        c.write("C1|client program AetherSDR\nC2|client gui\nC3|display panafall create x=800 y=300\n");
        QTRY_VERIFY((got += c.readAll()).contains("\nR3|0|"));
        QTRY_VERIFY((got += c.readAll()).indexOf('\n', got.indexOf("\nR3|0|") + 1) > 0);
        const auto pan = got.mid(got.indexOf("\nR3|0|") + 6).split(',').first();
        c.write("C4|slice create pan=" + pan + " freq=14.074 rxant=RX888 mode=USB\n");
        QTRY_VERIFY_WITH_TIMEOUT(w.findChild<QLabel *>("letter"), 8000);
        QCOMPARE(w.findChild<QLabel *>("dial")->text(), "14.074,000 kHz");
        shot(w, "slices");
        // The page AetherSDR opens with the device that receives, not with the first one switched on.
        auto box = w.findChild<AetherPage *>()->findChild<Combo *>();
        w.open(MainWindow::Aether);
        QVERIFY(box->currentText().startsWith("RX888"));
        w.open(MainWindow::Home);
        c.write("C5|slice create pan=" + pan + " freq=7.074 rxant=SDRPLAY mode=LSB\n"); // the new one is active
        QTRY_COMPARE_WITH_TIMEOUT(w.findChildren<QLabel *>("letter").size(), 2, 8000);
        w.open(MainWindow::Aether);
        QVERIFY(box->currentText().startsWith("SDRplay"));
        w.open(MainWindow::Home);
        int n = 0;
        w.ask = [&](const QString &q) { n += q.contains("verbunden"); return false; };
        w.close();
        QCOMPARE(n, 1); // a connected program is not cut off without a question
        c.disconnectFromHost();
        QTRY_VERIFY_WITH_TIMEOUT(!w.findChild<QLabel *>("letter"), 15000);
        end(w);
    }

    void showsTheRealFlexRadio() {
        Overview o;
        o.show({{"Online", true}}, {});
        auto card = o.findChild<FlexCard *>();
        QVERIFY(card && card->isHidden());
        o.show({{"Online", true}, {"Flex", QJsonObject{{"Online", true}, {"State", "FLEX-6600 bereit"}, {"Entry", "Shack_via_SDR-Nanny"}}}}, {});
        QVERIFY(!card->isHidden());
        QStringList l;
        for (auto x : card->findChildren<QLabel *>())
            l << x->text();
        QVERIFY(l.join('|').contains("FLEX-6600 bereit") && l.join('|').contains("Shack_via_SDR-Nanny"));
        auto port = o.findChild<BridgeCard *>();
        QVERIFY(port && port->isHidden());
        o.show({{"Online", true}, {"Bridge", QJsonObject{{"Port", 8063}, {"State", "SDRPLAY in Betrieb"}, {"Listeners", 2}}}}, {});
        QVERIFY(card->isHidden() && !port->isHidden());
        l.clear();
        for (auto x : port->findChildren<QLabel *>())
            l << x->text();
        QVERIFY(l.join('|').contains("http://dieser-Rechner:8063") && l.join('|').contains("SDRPLAY in Betrieb"));
        QCOMPARE(port->findChild<Pill *>()->text(), QString("2 Hörer"));
        o.clear({});
        QVERIFY(port->isHidden());
    }

    void keepsTheLevelSetByHand() {
        Overview o;
        QSignalSpy sent(&o, &Overview::audio), kept(&o, &Overview::levelled);
        const QJsonObject t{{"Name", "FTDX10"}, {"State", "da"}, {"Online", true}, {"TX", true}, {"Drive", -1}, {"Audio", -12}};
        o.show({{"Online", true}, {"TRX", QJsonArray{t}}}, {});
        auto card = o.findChild<TRXCard *>();
        QVERIFY(card);
        card->findChildren<Level *>()[1]->findChild<QSlider *>()->setValue(-127);
        QCOMPARE(sent.size(), 1);
        QCOMPARE(sent[0][1].toDouble(), -12.7);
        o.clear({}); // the engine ends before the second is over
        QCOMPARE(kept.size(), 1);
        QCOMPARE(kept[0][1].toDouble(), -12.7);

        write("");
        Engine e(args());
        QSignalSpy saved(&e, &Engine::saved);
        QElapsedTimer t0;
        t0.start();
        for (const char *v : {"-12.1", "-12.2", "-12.3"})
            e.saveLater({{"ftdx10-audio-gain", v}});
        QVERIFY(t0.elapsed() < 150); // the window goes on
        e.settle();
        QCOMPARE(saved.size(), 2); // the second one was overtaken
        QCOMPARE(saved[1][1].toString(), "");
        QFile f(conf());
        QVERIFY(f.open(QIODevice::ReadOnly));
        QVERIFY(f.readAll().contains("-12.3"));
    }

    void receiverCard() {
        QJsonObject s{{"Name", "AIRSPYHF"}, {"State", "da"}, {"Online", true}, {"Lo", -48}, {"Hi", 6}, {"WebPort", 8071}};
        SourceCard c(s);
        const auto port = [&] { return std::ranges::any_of(c.findChildren<QLabel *>(), [](auto l) { return !l->isHidden() && l->text().contains("Web-888, Port 8071"); }); };
        c.show(s);
        QVERIFY(port());
        s["WebPort"] = 0; // web is off
        c.show(s);
        QVERIFY(!port());
    }

    void transmitterCard() {
        const auto row = [](const char *control, const char *effect, int where) { return QJsonObject{{"Control", control}, {"Effect", effect}, {"Where", where}}; };
        QJsonObject t{{"Name", "SUNSDR"}, {"State", "da"}, {"Online", true}, {"TX", true}, {"Drive", 100},
            {"Map", QJsonArray{row("RF Power", "Leistungseinstellung des Geräts", 0), row("TUNE", "Träger mit der Tune Power, höchstens 15 s", 0), row("VOX", "mit Absicht aus", 2), row("Drive", "Aussteuerung des Signals", 1)}}};
        TRXCard c(t);
        c.show(t);
        const auto levels = c.findChildren<Level *>();
        QCOMPARE(levels.size(), 2); // power is worked in AetherSDR
        QVERIFY(levels[1]->isHidden());
        QCOMPARE(levels[0]->value(), 100);
        QVERIFY(!levels[0]->isHidden() && levels[0]->findChild<Hint *>()->toolTip().size() > 40);
        auto more = c.findChild<QPushButton *>();
        const auto pos = [&](const QString &text) { // the row in the table, -1 while it is folded
            for (auto l : c.findChildren<QLabel *>())
                if (l->text() == text)
                    if (auto g = qobject_cast<QGridLayout *>(l->parentWidget()->layout()); g && !l->parentWidget()->isHidden()) {
                        int r, k, rs, cs;
                        g->getItemPosition(g->indexOf(l), &r, &k, &rs, &cs);
                        return r;
                    }
            return -1;
        };
        QVERIFY(!more->isHidden() && pos("VOX") < 0);
        more->click();
        QVERIFY(pos("RF Power") > 0 && pos("TUNE") > pos("RF Power") && pos("Drive") > pos("TUNE") && pos("VOX") > pos("Drive"));
        c.show(t); // stays open
        QVERIFY(pos("VOX") > 0);
        if (qEnvironmentVariableIsSet("SDR_NANNY_SHOTS")) {
            c.resize(520, c.heightForWidth(520) > 0 ? c.heightForWidth(520) : c.sizeHint().height());
            c.grab().save(qEnvironmentVariable("SDR_NANNY_SHOTS") + "/trx.png");
        }
        QSignalSpy moved(&c, &TRXCard::driveMoved);
        levels[0]->findChild<QSlider *>()->setValue(60);
        QCOMPARE(moved.size(), 1);
        QCOMPARE(moved[0][0].toInt(), 60);
        c.show(t); // an older report does not take it back at once
        QCOMPARE(levels[0]->value(), 60);
        t["Drive"] = -1; // a transceiver that makes its signal itself
        t["Map"] = QJsonArray{};
        t["Audio"] = -11.8;
        c.show(t);
        QVERIFY(!levels[1]->isHidden() && levels[1]->value() == -118); // tenths
        QVERIFY(levels[0]->isHidden() && more->isHidden() && pos("VOX") < 0);

        auto level = c.findChild<QPushButton *>("level");
        QVERIFY(level->parentWidget()->isHidden()); // no power meter
        QSignalSpy wanted(&c, &TRXCard::levelWanted), found(&c, &TRXCard::levelled);
        t["Level"] = QJsonObject{{"Busy", false}, {"Text", ""}, {"Done", 1}, {"DB", -9.0}}; // found before this window looked
        c.show(t);
        QVERIFY(!level->parentWidget()->isHidden() && found.isEmpty());
        auto away = t;
        away.remove("Level"); // the radio is switched off and on
        c.show(away);
        c.show(t);
        QCOMPARE(found.size(), 0);
        level->click();
        t["Level"] = QJsonObject{{"Busy", true}, {"Text", "misst …"}, {"Done", 1}, {"DB", -9.0}};
        c.show(t);
        QCOMPARE(level->text(), QString("Abbrechen"));
        level->click();
        QCOMPARE(wanted.size(), 2);
        QVERIFY(wanted[0][0].toBool() && !wanted[1][0].toBool());
        t["Level"] = QJsonObject{{"Busy", false}, {"Text", "Eingepegelt"}, {"Done", 2}, {"DB", -7.4}};
        c.show(t);
        c.show(t);
        QCOMPARE(found.size(), 1);
        QCOMPARE(found[0][0].toDouble(), -7.4);
        QSignalSpy byHand(&c, &TRXCard::audioMoved);
        levels[1]->findChild<QSlider *>()->setValue(-85);
        levels[1]->findChild<QSlider *>()->setValue(-86);
        QCOMPARE(byHand.size(), 2);
        QCOMPARE(byHand[1][0].toDouble(), -8.6);
        QCOMPARE(found.size(), 1); // saved once, when the hand has left it
        QTRY_COMPARE_WITH_TIMEOUT(found.size(), 2, 3000);
        QCOMPARE(found[1][0].toDouble(), -8.6);
        const auto complains = [&] {
            for (auto l : c.findChildren<QLabel *>())
                if (!l->isHidden() && l->text().contains("nur bis zum Neustart"))
                    return true;
            return false;
        };
        c.notKept("voll");
        c.show(t);
        QVERIFY(complains());
        levels[1]->findChild<QSlider *>()->setValue(-80);
        c.show(t);
        QVERIFY(!complains());

        auto unlock = c.findChild<QPushButton *>("unlock");
        QVERIFY(unlock->isHidden());
        t["Locked"] = "Senden gesperrt";
        c.show(t);
        QVERIFY(!unlock->isHidden());
        QSignalSpy released(&c, &TRXCard::unlockWanted);
        unlock->click();
        QCOMPARE(released.size(), 1);
    }

    // Each device has its marks, from the engine's list, and the picture knows every control in it.
    void marksWhatDoesNotWork() {
        write("sunsdr = auto\n");
        Engine engine(args());
        QString error;
        const auto d = engine.describe(&error);
        QVERIFY2(error.isEmpty(), qPrintable(error));
        AetherPage page;
        page.resize(1120, 1000);
        page.load(d);
        auto box = page.findChild<Combo *>();
        QVERIFY(box->currentText().startsWith("RX888")); // the simulated one is on
        const auto at = [&](const QString &control) { return page.picture->where(control); };
        const auto pick = [&](const QString &title) { box->setCurrentIndex(box->findText(title, Qt::MatchStartsWith)); };
        const int icom = box->findText("Icom");
        QVERIFY(icom > 0 && !(box->model()->flags(box->model()->index(icom, 0)) & Qt::ItemIsEnabled)); // a maker is a heading
        QVERIFY(box->findText("IC7610") > icom && box->findText("IC7760") > icom && box->findText("IC7110") > icom);
        QCOMPARE(at("vfo/Noise blanker"), int(AetherPicture::InAether));
        QCOMPARE(at("menu/Add tracking notch filter"), int(AetherPicture::Nowhere));
        QCOMPARE(at("tx/Tune"), int(AetherPicture::Elsewhere));
        pick("KiwiSDR");
        QCOMPARE(at("vfo/Noise blanker"), int(AetherPicture::Nowhere));
        QCOMPARE(at("rx/RIT increase"), int(AetherPicture::InAether)); // a "*" in the list
        pick("FTDX10");
        QCOMPARE(at("tx/ATU tune"), int(AetherPicture::InAether));
        QCOMPARE(at("tx/SWR gauge"), int(AetherPicture::InAether)); // RM5 and RM6
        QCOMPARE(at("vfo/Noise blanker"), int(AetherPicture::Elsewhere));
        pick("IC7610");
        QCOMPARE(at("tx/SWR gauge"), int(AetherPicture::Nowhere));
        pick("SunSDR2");
        QVERIFY(box->currentText().contains("eingeschaltet"));
        QCOMPARE(at("tx/ATU tune"), int(AetherPicture::Nowhere));
        QCOMPARE(at("tx/SWR gauge"), int(AetherPicture::InAether));
        page.load(d);
        QVERIFY(box->currentText().startsWith("SunSDR2")); // saving settings does not change the page
        const auto hear = [&](const char *source) { page.chooseReceiver({QJsonObject{{"Source", "RX888"}}, QJsonObject{{"Source", source}, {"Active", true}}}); };
        hear("IC7610");
        QVERIFY(box->currentText().startsWith("IC7610"));
        hear("FTDX10"); // its receiver is the SDRplay on the RF tap
        QVERIFY(box->currentText().startsWith("SDRplay"));
        hear("MYKIWI");
        QVERIFY(box->currentText().startsWith("KiwiSDR"));
        page.chooseReceiver({QJsonObject{{"Source", "SUNSDR"}}}); // none is active
        QVERIFY(box->currentText().startsWith("SunSDR2"));
        page.chooseReceiver({}); // nobody listens
        QVERIFY(box->currentText().startsWith("SunSDR2"));
        if (const auto to = qEnvironmentVariable("SDR_NANNY_SHOTS"); !to.isEmpty())
            for (const auto &x : d["Aether"].toArray()) {
                AetherPicture p;
                p.resize(p.sizeHint());
                p.show(x.toObject()["Map"].toArray());
                QVERIFY(p.grab().save(to + "/AetherSDR-" + x.toObject()["Title"].toString().replace(' ', '-') + ".png"));
            }
    }

    void tellsAboutANewAether() {
        qputenv("SDR_NANNY_AETHER", "1.0");
        write("");
        MainWindow w(args());
        w.show();
        auto news = w.findChild<QFrame *>("news");
        QVERIFY(news && news->isHidden());
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 20000);
        qputenv("SDR_NANNY_AETHER", "99.1.0"); // updated while this runs: seen when it connects
        QTcpSocket s;
        s.connectToHost("127.0.0.1", port.toUShort());
        QVERIFY(s.waitForConnected(5000));
        QTRY_VERIFY_WITH_TIMEOUT(!news->isHidden(), 10000);
        QVERIFY(news->findChild<QLabel *>()->text().contains("99.1.0"));
        shot(w, "news");
        s.disconnectFromHost();
        end(w);
        qunsetenv("SDR_NANNY_AETHER");
    }

    void percentIsASlider() {
        write("sunsdr-power = 35\n");
        MainWindow w(args());
        w.show();
        w.open(MainWindow::Settings);
        QTRY_VERIFY_WITH_TIMEOUT(w.findChild<Level *>("sunsdr-power"), 10000);
        auto power = w.findChild<Level *>("sunsdr-power"), drive = w.findChild<Level *>("sunsdr-drive");
        QCOMPARE(power->value(), 35);
        QCOMPARE(drive->value(), 100);
        auto save = button(w, "Speichern und neu starten");
        QVERIFY(!save->isEnabled());
        drive->findChild<QSlider *>()->setValue(70);
        QVERIFY(save->isEnabled());
        save->click();
        QTRY_VERIFY(read().contains("sunsdr-drive = 70") && read().contains("sunsdr-power = 35"));
        end(w);
    }

    void savesAndRestarts() {
        write("# mein Kommentar\r\nrx888-gain = 3   # dB\r\n");
        MainWindow w(args());
        w.show();
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 20000);
        w.open(MainWindow::Settings);
        auto gain = w.findChild<QLineEdit *>("rx888-gain");
        QVERIFY(gain);
        QCOMPARE(gain->text(), "3");
        auto save = button(w, "Speichern und neu starten");
        QVERIFY(!save->isEnabled());

        gain->setText("laut"); // refused, nothing is written
        save->click();
        QVERIFY(read().contains("rx888-gain = 3"));
        shot(w, "refused");

        gain->setText("9");
        auto port = w.findChild<QComboBox *>("ftdx10");
        port->setEditText("COM99");
        w.findChild<Toggle *>("ftdx10-on")->click();
        w.findChild<Toggle *>("ftdx10-tx")->click();
        QString asked;
        w.ask = [&](const QString &q) { asked = q; return false; };
        save->click();
        QVERIFY(asked.contains("FTDX10"));
        QVERIFY(!read().contains("COM99"));

        w.findChild<Toggle *>("ftdx10-tx")->click();
        asked.clear();
        save->click();
        QVERIFY(asked.isEmpty());
        const auto text = read();
        QVERIFY(text.contains("rx888-gain = 9") && text.contains("# dB") && text.contains("# mein Kommentar"));
        QVERIFY(text.contains("ftdx10 = COM99") && !text.contains("ftdx10-tx"));
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 25000);
        w.open(MainWindow::Home);
        QTRY_VERIFY(button(w, "Übersicht")->isChecked());
        shot(w, "transceiver");
        end(w);
    }

    // Only what is switched on is searched and has its settings.
    void switchesDevices() {
        write("ftdx10 = COM99\nftdx10-on = false\nftdx10-tx = true\n");
        MainWindow w(args());
        w.show();
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 20000);
        QCOMPARE(w.findChildren<SourceCard *>().size(), 1);
        w.open(MainWindow::Devices);
        const auto tab = [&](const QString &text) {
            for (auto b : w.findChildren<QPushButton *>("tab"))
                if (b->text() == text)
                    return !b->isHidden();
            return false;
        };
        QVERIFY(w.findChild<Toggle *>("rx888")->isChecked());
        for (auto b : w.findChildren<QPushButton *>("fold")) // at the start: open only with a device that is on
            QCOMPARE(b->isChecked(), b->accessibleName() == "RX888");
        QVERIFY(w.findChild<Toggle *>("rx888")->isVisible() && !w.findChild<Toggle *>("ftdx10-on")->isVisible());
        QVERIFY(tab("RX888") && !tab("FTDX10") && !tab("Airspy HF+ Discovery"));
        auto save = button(w, "Speichern und neu starten");
        QVERIFY(save->isVisible() && !save->isEnabled());

        w.findChild<Toggle *>("ftdx10-on")->click(); // may transmit again: not without a question
        QString asked;
        w.ask = [&](const QString &q) { asked = q; return false; };
        save->click();
        QVERIFY(asked.contains("FTDX10"));
        w.findChild<Toggle *>("ftdx10-on")->click();
        QVERIFY(!save->isEnabled());

        write("ftdx10 = COM99\nftdx10-on = 0\nftdx10-tx = true\nsunsdr-tx = true\n"); // edited meanwhile
        w.findChild<Toggle *>("sunsdr-on")->click();
        asked.clear();
        save->click();
        QVERIFY(asked.contains("SunSDR2"));
        w.findChild<Toggle *>("sunsdr-on")->click();
        write("ftdx10 = COM99\nftdx10-on = false\nftdx10-tx = true\n");

        w.findChild<Toggle *>("discovery")->click();
        w.findChild<Toggle *>("rx888")->click();
        QVERIFY(!tab("RX888") && tab("Airspy HF+ Discovery"));
        shot(w, "devices");
        save->click();
        QVERIFY(read().contains("discovery = true") && read().contains("rx888 = false"));
        QTRY_VERIFY_WITH_TIMEOUT(pill(w) != "Bereit für AetherSDR", 5000);
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 25000);
        w.open(MainWindow::Home);
        QTRY_COMPARE(w.findChildren<SourceCard *>().size(), 1);
        shot(w, "airspy");

        w.open(MainWindow::Devices);
        const auto maker = [&](const QString &name) {
            for (auto b : w.findChildren<QPushButton *>("fold"))
                if (b->accessibleName() == name)
                    return b;
            return static_cast<QPushButton *>(nullptr);
        };
        QVERIFY(maker("Airspy")->isChecked() && w.findChild<Toggle *>("airspyhf")->isVisible()); // one of them is on
        QVERIFY(maker("Airspy")->text().contains("eingeschaltet: Airspy HF+ Discovery"));
        QVERIFY(!maker("Yaesu")->isChecked()); // was switched on and off again
        maker("Airspy")->click();
        QVERIFY(!w.findChild<Toggle *>("airspyhf")->isVisible() && maker("Airspy")->text().contains("Discovery")); // still tells
        QVERIFY(!maker("Icom")->isChecked() && !w.findChild<Toggle *>("ic7610-on")->isVisible());
        for (auto b : w.findChildren<QPushButton *>("fold"))
            if (!b->isChecked())
                b->click();
        QVERIFY(w.findChild<Toggle *>("ic7760-on")->isVisible() && w.findChild<Toggle *>("ic7110-on")->isVisible());
        shot(w, "makers");
        int secrets = 0; // the network passwords of IC-7851 and IC-7800
        for (auto e : w.findChildren<QLineEdit *>())
            secrets += e->echoMode() == QLineEdit::Password;
        QCOMPARE(secrets, 2);
        for (auto t : w.findChildren<Toggle *>())
            if (t->isVisible() && !t->isChecked())
                t->click();
        w.open(MainWindow::Settings);
        shot(w, "all");
        QVERIFY(w.width() <= 1120);
        button(w, "Verwerfen")->click();

        w.open(MainWindow::Devices); // nothing left to receive with
        w.findChild<Toggle *>("discovery")->click();
        save->click();
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Angehalten", 15000);
        shot(w, "nothing");
        button(w, "Geräte öffnen")->click();
        QVERIFY(button(w, "Geräte")->isChecked());
        w.close();
        QTRY_VERIFY_WITH_TIMEOUT(!w.isVisible(), 12000);
    }

    void choosesOnTheMap() {
        QFile f(dir.filePath("receivers.json"));
        QVERIFY(f.open(QIODevice::WriteOnly));
        // no raw string: moc loses the class after one
        f.write(QByteArray("[{'Kind':'KiwiSDR','URL':'http://list.example/','At':'2026-01-02T03:04:05Z','Receivers':["
                           "{'Kind':'KiwiSDR','Name':'<b>Eins</b>','URL':'http://127.0.0.1:9','Place':'Köln, Germany','Lat':50.9,'Lon':7,'Hi':30000000,'Users':1,'Places':4,'Open':true},"
                           "{'Kind':'KiwiSDR','Name':'Gesperrt','URL':'http://127.0.0.2:9','Place':'Perth','Lat':-32,'Lon':116,'Why':'Der Betreiber erlaubt nur den Browser.'}]},"
                           "{'Kind':'OpenWebRX','URL':'http://other.example/','At':'2026-01-02T03:04:05Z','Error':'keine Antwort','Receivers':["
                           "{'Kind':'OpenWebRX','Name':'Drei','URL':'http://127.0.0.3:9','Place':'Lima','Lat':-12,'Lon':-77,'Open':true}]}]").replace('\'', '"'));

        f.close();
        qputenv("SDR_NANNY_DIRECTORY", f.fileName().toUtf8());
        write("");
        MainWindow w(args());
        w.show();
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 20000);
        w.open(MainWindow::Map);
        auto map = w.findChild<WorldMap *>();
        const auto says = [&](const QString &text) {
            for (auto l : w.findChildren<QLabel *>())
                if (l->isVisible() && l->text().contains(text))
                    return true;
            return false;
        };
        QTRY_VERIFY_WITH_TIMEOUT(says("list.example"), 10000);
        QVERIFY(says("keine Antwort"));
        const auto click = [&](double lat, double lon) { QTest::mouseClick(map, Qt::LeftButton, {}, map->screen(lat, lon).toPoint()); };

        click(-32, 116); // only for the browser
        QTRY_VERIFY(says("erlaubt nur den Browser"));
        QVERIFY(!button(w, "Als RX-Antenne hinzufügen"));
        click(50.9, 7);
        QTRY_VERIFY(says("<b>Eins</b>"));
        button(w, "Als RX-Antenne hinzufügen")->click();
        QTRY_VERIFY(says("KOELN"));
        QVERIFY(!button(w, "Als RX-Antenne hinzufügen"));
        w.findChild<QLineEdit *>("search")->setText("lima");
        QTRY_VERIFY(says("Drei") && !says("<b>Eins</b>"));
        button(w, "Zu OpenWebRX hinzufügen")->click();
        QTRY_VERIFY(says("Port 8074"));
        shot(w, "chosen");
        button(w, "Speichern und neu starten")->click();
        QVERIFY2(read().contains("kiwi = KOELN@http://127.0.0.1:9") && read().contains("openwebrx = http://127.0.0.3:9"), read());
        QTRY_VERIFY_WITH_TIMEOUT(pill(w) != "Bereit für AetherSDR", 5000);
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 25000);
        w.open(MainWindow::Home);
        QTRY_VERIFY_WITH_TIMEOUT(says("KOELN"), 5000);
        shot(w, "remote");
        w.open(MainWindow::Map);
        button(w, "Entfernen")->click();
        QTRY_VERIFY(!says("KOELN"));
        auto own = w.findChild<QLineEdit *>("own"); // one that is in no list, with a port of its own
        own->setText("kein Rechner");
        button(w, "Kiwi / Web-888")->click();
        QVERIFY(says("keine Adresse"));
        own->setText("192.0.2.5:8099");
        button(w, "Kiwi / Web-888")->click();
        QTRY_VERIFY(says("192.0.2.5:8099") && says("Hinzugefügt"));
        shot(w, "own");
        own->setText("proxy.example:80/kiwi2/");
        button(w, "Kiwi / Web-888")->click();
        QVERIFY(says("ohne Pfad") && !says("proxy.example"));
        own->setText("ic7300.example:8073"); // the name belongs to the radio
        button(w, "Kiwi / Web-888")->click();
        QTRY_VERIFY(says("IC7300-2"));
        const auto far = map->screen(-32, 116);
        map->zoomBy(4, map->screen(50.9, 7)); // stays under the cursor
        QVERIFY(QLineF(map->screen(-32, 116), far).length() > 100);
        end(w);
        qunsetenv("SDR_NANNY_DIRECTORY");
    }

    void antennaNames() {
        Receiver r;
        r.place = "Sankt Pölten / Süd, Austria";
        QCOMPARE(MapPage::antennaName(r, {}), "SANKT-POELTE");
        QCOMPARE(MapPage::antennaName(r, {"SANKT-POELTE"}), "SANKT-POELTE-2");
        r.place = "東京";
        QCOMPARE(MapPage::antennaName(r, {}), "KIWI");
    }

    void ownAddresses() {
        QCOMPARE(MapPage::ownAddress(" 192.168.1.50:8099 "), "http://192.168.1.50:8099");
        QCOMPARE(MapPage::ownAddress("kiwi.local"), "http://kiwi.local:8073");
        QCOMPARE(MapPage::ownAddress("https://sdr.example/"), "https://sdr.example");
        for (const char *bad : {"", "a b", "ftp://x", "a@b", "a,b", "x:99999", "http://"})
            QCOMPARE(MapPage::ownAddress(bad), "");
    }

    // With the real lists, for a look at it: SDR_NANNY_DIRECTORY and SDR_NANNY_SHOTS must be set.
    void looksLikeAMap() {
        if (!qEnvironmentVariableIsSet("SDR_NANNY_DIRECTORY") || !qEnvironmentVariableIsSet("SDR_NANNY_SHOTS"))
            QSKIP("no list, no pictures");
        write("");
        MainWindow w(args());
        w.show();
        w.open(MainWindow::Map);
        auto map = w.findChild<WorldMap *>();
        QTRY_VERIFY_WITH_TIMEOUT(w.findChildren<QLabel *>().size() && button(w, "Aktualisieren")->isEnabled(), 10000);
        shot(w, "map");
        map->zoomBy(9, map->screen(50.9, 9));
        w.findChild<QLineEdit *>("search")->setText("dipole");
        QElapsedTimer t;
        t.start();
        for (int i = 0; i < 20; i++) {
            map->zoomBy(i % 2 ? 1.1 : 1 / 1.1, {100, 100});
            map->repaint();
        }
        qInfo() << "ms per picture" << t.elapsed() / 20.0;
        shot(w, "europe");
        end(w);
    }

    void repairsABadConfiguration() {
        write("quatsch = 1\n");
        MainWindow w(args());
        w.show();
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Angehalten", 10000);
        bool shown = false;
        for (auto l : w.findChildren<QLabel *>())
            shown |= l->isVisible() && l->text().contains("quatsch");
        QVERIFY(shown);
        shot(w, "error");
        w.open(MainWindow::Settings);
        button(w, "Speichern und neu starten")->click();
        QVERIFY(read().contains("#quatsch = 1"));
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 20000);
        end(w);
    }

    // One click on X is enough, also when the engine is not running. A stray word must not start an engine we do not control.
    void closesWhileStopped() {
        write("");
        MainWindow w(args() + QStringList{"unsinn"});
        w.show();
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Angehalten", 5000);
        w.close();
        QTRY_VERIFY_WITH_TIMEOUT(!w.isVisible(), 2000);
    }

    // This program plays an engine that fails while it ends.
    void tellsWhenTheEngineFailsToEnd() {
        const auto real = qgetenv("SDR_NANNY_ENGINE");
        const auto back = qScopeGuard([&] { qputenv("SDR_NANNY_ENGINE", real); }); // also when a check fails
        qputenv("SDR_NANNY_ENGINE", QCoreApplication::applicationFilePath().toUtf8());
        {
            MainWindow w({});
            w.show();
            QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 5000);
            QString told;
            w.tell = [&](const QString &s) { told = s; };
            w.close();
            QTRY_VERIFY_WITH_TIMEOUT(!w.isVisible(), 5000);
            QVERIFY(told.contains("auf Empfang"));
        }
    }

    // This program plays an engine with an update, which ends badly: nothing is replaced, and not tried again in circles.
    void doesNotInstallAfterABadEnd() {
        const auto real = qgetenv("SDR_NANNY_ENGINE");
        const auto back = qScopeGuard([&] { qputenv("SDR_NANNY_ENGINE", real); }); // also when a check fails
        qputenv("SDR_NANNY_ENGINE", QCoreApplication::applicationFilePath().toUtf8());
        QTemporaryDir d;
        const auto mark = d.filePath("installed");
        qputenv("TEST_INSTALLED", mark.toUtf8());
        {
            MainWindow w({});
            w.show();
            auto news = w.findChild<QFrame *>("news");
            auto button = news->findChild<QPushButton *>();
            QTRY_VERIFY_WITH_TIMEOUT(!news->isHidden() && button->isVisible(), 25000); // the first look
            int told = 0;
            w.tell = [&](const QString &s) { told += s.contains("auf Empfang"); };
            button->click();
            QTRY_COMPARE_WITH_TIMEOUT(told, 1, 5000);
            QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 5000);
            QVERIFY(news->findChild<QLabel *>()->text().contains("nicht einspielen"));
            QVERIFY(!button->isVisible());
            QTest::qWait(6000); // longer than between two looks whether nobody is connected
            QCOMPARE(told, 1);
            w.close();
            QTRY_VERIFY_WITH_TIMEOUT(!w.isVisible(), 5000);
            QVERIFY(!w.startAgain());
        }
        QVERIFY(!QFile::exists(mark));
        qunsetenv("TEST_INSTALLED");
    }

    // The engine has died by itself, and somebody clicks: first the radios have to be looked at.
    void doesNotInstallAfterACrash() {
        const auto real = qgetenv("SDR_NANNY_ENGINE");
        const auto back = qScopeGuard([&] {
            qputenv("SDR_NANNY_ENGINE", real);
            qunsetenv("TEST_INSTALLED");
            qunsetenv("TEST_CRASH");
        });
        qputenv("SDR_NANNY_ENGINE", QCoreApplication::applicationFilePath().toUtf8());
        QTemporaryDir d;
        const auto mark = d.filePath("installed");
        qputenv("TEST_INSTALLED", mark.toUtf8());
        qputenv("TEST_CRASH", "1");
        MainWindow w({});
        w.show();
        w.tell = [](const QString &) {};
        auto news = w.findChild<QFrame *>("news");
        auto button = news->findChild<QPushButton *>();
        QTRY_VERIFY_WITH_TIMEOUT(button->isVisible(), 25000);
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Angehalten", 5000);
        button->click();
        QTest::qWait(1500);
        QVERIFY(!QFile::exists(mark));
        QVERIFY(news->findChild<QLabel *>()->text().contains("nicht einspielen"));
        w.close();
        QTRY_VERIFY_WITH_TIMEOUT(!w.isVisible(), 5000);
        QVERIFY(!QFile::exists(mark));
    }

    void asksBeforeLosingChanges() {
        write("discovery = true\nsdrplay-on = true\n");
        MainWindow w(args());
        w.show();
        w.open(MainWindow::Settings);
        w.findChild<QLineEdit *>("call")->setText("TEST");
        int n = 0;
        w.ask = [&](const QString &) { n++; return false; };
        w.close();
        QCOMPARE(n, 1);
        QVERIFY(w.isVisible());
        for (int i = 0; auto b : w.findChildren<QPushButton *>("tab")) {
            if (b->isHidden())
                continue;
            b->click();
            shot(w, QString("settings%1").arg(i++));
        }
        w.open(MainWindow::Log);
        shot(w, "log");
        end(w);
    }
};

int main(int argc, char **argv) {
    if (argc > 1 && !qstrcmp(argv[1], "-describe"))
        return puts("{}") < 0;
    if (argc > 1 && !qstrcmp(argv[1], "-update-run=look"))
        return puts("{\"Version\":\"99.0.0\",\"Newer\":true,\"Ready\":true}") < 0;
    if (argc > 1 && !qstrcmp(argv[1], "-update-run=install")) {
        QFile f(qEnvironmentVariable("TEST_INSTALLED"));
        return f.open(QIODevice::WriteOnly) ? 0 : 1;
    }
    if (argc > 1 && !qstrcmp(argv[1], "-app")) {
        puts("{\"Info\":{\"Name\":\"x\",\"Online\":true}}");
        fflush(stdout);
        while (!qEnvironmentVariableIsSet("TEST_CRASH") && getchar() != EOF) {
        }
        return 3;
    }
    QApplication app(argc, argv);
    QStandardPaths::setTestModeEnabled(true);
    QTemporaryDir store; // not the user's window position
    QSettings::setDefaultFormat(QSettings::IniFormat);
    QSettings::setPath(QSettings::IniFormat, QSettings::UserScope, store.path());
    QApplication::setStyle(QStyleFactory::create("Fusion"));
    Theme::apply();
    TestApp t;
    return QTest::qExec(&t, argc, argv);
}
#include "test_app.moc"
