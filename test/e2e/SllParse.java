// Prints "<path>:<line>:<column>: <token>" for each given script that
// Nextflow's own parser cannot parse in ANTLR's fast SLL mode, which it tries
// first, before it parses the script again in LL mode. Run from source with
// Nextflow's jar as the class path (sllparse_test.go).

import java.nio.file.Files;
import java.nio.file.Path;
import nextflow.script.parser.ScriptLexer;
import nextflow.script.parser.ScriptParser;
import org.antlr.v4.runtime.BailErrorStrategy;
import org.antlr.v4.runtime.CharStreams;
import org.antlr.v4.runtime.CommonTokenStream;
import org.antlr.v4.runtime.Token;
import org.antlr.v4.runtime.atn.PredictionMode;
import org.antlr.v4.runtime.misc.ParseCancellationException;

public class SllParse {
    public static void main(String[] paths) throws Exception {
        for (String path : paths) {
            ScriptLexer lexer = new ScriptLexer(CharStreams.fromString(Files.readString(Path.of(path))));
            ScriptParser parser = new ScriptParser(new CommonTokenStream(lexer));
            lexer.removeErrorListeners();
            parser.removeErrorListeners();
            parser.getInterpreter().setPredictionMode(PredictionMode.SLL);
            parser.setErrorHandler(new BailErrorStrategy());

            boolean parsed;
            try {
                parser.compilationUnit();
                parsed = parser.getNumberOfSyntaxErrors() == 0;
            } catch (ParseCancellationException e) {
                parsed = false;
            }

            if (!parsed) {
                Token at = parser.getCurrentToken();
                System.out.println(path + ":" + at.getLine() + ":" + at.getCharPositionInLine() + ": " + at.getText().strip());
            }
        }
    }
}
